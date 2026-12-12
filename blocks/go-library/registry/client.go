package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/imagelayout"

	"github.com/distribution/reference"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/types"
	godigest "github.com/opencontainers/go-digest"
)

const (
	documentDeadline    = 5 * time.Minute
	downloadCheckPeriod = 5 * time.Second
)

var (
	registryRetryBackoff = remote.Backoff{Duration: time.Second, Factor: 3, Jitter: 0.1, Steps: 3}
	retriedStatusCodes   = []int{
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout,
	}
	errDownloadStalled = errors.New("the download stopped making progress")
	errDownloadTooSlow = errors.New("the download is slower than the lowest download speed taken")
	ErrSavingDownload  = errors.New("could not save the download")
)

type DownloadLimits struct {
	GracePeriod           time.Duration
	MinimumBytesPerSecond int64
	StallLimit            time.Duration
}

type Client struct {
	transport http.RoundTripper
	limits    *DownloadLimits
}

func NewClient(localNetwork []netip.Prefix, limits *DownloadLimits) *Client {
	return &Client{transport: newTransport(localNetwork), limits: limits}
}

type registryProblem struct {
	err error
}

func (p registryProblem) Error() string {
	return p.err.Error()
}

func (p registryProblem) Unwrap() error {
	return p.err
}

func IsRegistryProblem(err error) bool {
	return errors.As(err, new(registryProblem))
}

type Document struct {
	Digest    string
	MediaType types.MediaType
	Data      []byte
}

type Image struct {
	Name     reference.Named
	Root     Document
	Manifest *Document
	Config   Document
	Layers   []v1.Descriptor
	DiffIDs  []string
}

func (i Image) Documents() []Document {
	documents := []Document{i.Root}
	if i.Manifest != nil {
		documents = append(documents, *i.Manifest)
	}
	return append(documents, i.Config)
}

func (r *Client) options(ctx context.Context) []remote.Option {
	return []remote.Option{
		remote.WithContext(ctx),
		remote.WithTransport(r.transport),
		remote.WithAuth(authn.Anonymous),
		remote.WithRetryPredicate(isRetriedRegistryFailure),
		remote.WithRetryBackoff(registryRetryBackoff),
		remote.WithRetryStatusCodes(retriedStatusCodes...),
	}
}

func isRetriedRegistryFailure(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	temporary, isTemporaryKind := err.(interface{ Temporary() bool })
	return (isTemporaryKind && temporary.Temporary()) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, net.ErrClosed)
}

func repositoryOf(named reference.Named) (name.Repository, error) {
	return name.NewRepository(reference.Domain(named)+"/"+reference.Path(named), name.StrictValidation)
}

func (r *Client) call(
	ctx context.Context, deadline time.Duration, ask func(context.Context) error,
) error {
	callCtx, cancel := context.WithCancel(ctx)
	if deadline > 0 {
		callCtx, cancel = context.WithTimeout(ctx, deadline)
	}
	defer cancel()
	err := ask(callCtx)
	if err == nil || ctx.Err() != nil {
		return err
	}
	if problem := registryProblemOf(err, errors.Is(callCtx.Err(), context.DeadlineExceeded)); problem != "" {
		return registryProblem{fmt.Errorf("%s: %w", problem, err)}
	}
	return err
}

func registryProblemOf(err error, deadlinePassed bool) string {
	var answer *transport.Error
	var timeout net.Error
	var lookup *net.DNSError
	var connection *net.OpError
	switch {
	case errors.Is(err, ErrSavingDownload) || errors.As(err, new(notPublicAddress)):
		return ""
	case errors.As(err, &answer):
		switch {
		case !answer.Temporary():
			return ""
		case asksToWait(answer):
			return "the registry asks to wait (too many requests)"
		}
		return "the registry failed to answer"
	case deadlinePassed || errors.Is(err, errDownloadStalled) ||
		errors.Is(err, errDownloadTooSlow) || (errors.As(err, &timeout) && timeout.Timeout()):
		return "the registry did not answer in time"
	case errors.As(err, &lookup):
		if lookup.IsNotFound {
			return ""
		}
		return "the registry could not be reached"
	case (errors.As(err, &connection) && slices.Contains([]string{"dial", "read", "write"}, connection.Op)) ||
		isRetriedRegistryFailure(err):
		return "the registry could not be reached"
	}
	return ""
}

func asksToWait(answer *transport.Error) bool {
	if answer.StatusCode == http.StatusTooManyRequests {
		return true
	}
	for _, diagnostic := range answer.Errors {
		if diagnostic.Code == transport.TooManyRequestsErrorCode {
			return true
		}
	}
	return false
}

func (r *Client) ServesUnderName(
	ctx context.Context, named reference.Named, digest string,
) (v1.Descriptor, error) {
	repository, err := repositoryOf(named)
	if err != nil {
		return v1.Descriptor{}, err
	}
	var asked name.Reference = repository.Digest(digest)
	if tagged, isTagged := named.(reference.Tagged); isTagged {
		asked = repository.Tag(tagged.Tag())
	}
	served, err := r.head(ctx, asked)
	if err != nil {
		return v1.Descriptor{}, err
	}
	if served.Digest.String() != digest {
		return v1.Descriptor{}, errors.New("the registry serves another image under its name now")
	}
	return served, nil
}

func (r *Client) Find(ctx context.Context, named reference.Named) (v1.Descriptor, error) {
	repository, err := repositoryOf(named)
	if err != nil {
		return v1.Descriptor{}, err
	}
	var asked name.Reference
	switch named := named.(type) {
	case reference.Digested:
		asked = repository.Digest(named.Digest().String())
	case reference.Tagged:
		asked = repository.Tag(named.Tag())
	default:
		return v1.Descriptor{}, errors.New("the image name has neither a tag nor a digest")
	}
	found, err := r.head(ctx, asked)
	if err != nil {
		return v1.Descriptor{}, err
	}
	if digested, isDigested := named.(reference.Digested); isDigested && found.Digest.String() != digested.Digest().String() {
		return v1.Descriptor{}, errors.New("the registry serves another image under its digest")
	}
	return found, nil
}

func (r *Client) head(ctx context.Context, asked name.Reference) (v1.Descriptor, error) {
	var served *v1.Descriptor
	err := r.call(ctx, documentDeadline, func(ctx context.Context) error {
		var err error
		served, err = remote.Head(asked, r.options(ctx)...)
		return err
	})
	if err != nil {
		return v1.Descriptor{}, fmt.Errorf("could not ask the registry which image it serves under the name: %w", err)
	}
	return *served, nil
}

func (r *Client) Describe(ctx context.Context, named reference.Named, root v1.Descriptor) (Image, error) {
	image := Image{Name: named}
	repository, err := repositoryOf(named)
	if err != nil {
		return image, err
	}
	if image.Root, err = r.document(ctx, repository, root); err != nil {
		return image, err
	}
	manifest := image.Root
	if slices.Contains(imagelayout.IndexMediaTypes, image.Root.MediaType) {
		chosen, err := imagelayout.ManifestForThisPlatform(image.Root.Data)
		if err != nil {
			return image, err
		}
		if manifest, err = r.document(ctx, repository, chosen); err != nil {
			return image, err
		}
		if manifest.MediaType != chosen.MediaType {
			return image, errors.New("the image's index describes its platform's manifest differently than it is")
		}
		image.Manifest = &manifest
	}
	if !slices.Contains(imagelayout.ManifestMediaTypes, manifest.MediaType) {
		return image, fmt.Errorf("the image is of a kind that is not taken: %s", manifest.MediaType)
	}
	return image, r.describeParts(ctx, repository, manifest.Data, &image)
}

func (r *Client) document(
	ctx context.Context, repository name.Repository, declared v1.Descriptor,
) (Document, error) {
	digest := declared.Digest.String()
	if !imagelayout.IsDigest(digest) {
		return Document{}, fmt.Errorf("the registry's description %s is not named by a sha256 digest", digest)
	}
	if declared.Size < 0 || declared.Size > imagelayout.LargestDescription {
		return Document{}, fmt.Errorf("the registry's description %s is larger than descriptions taken", digest)
	}
	var data []byte
	var contentType string
	err := r.call(ctx, documentDeadline, func(ctx context.Context) error {
		var err error
		data, contentType, err = r.manifestOrIndex(ctx, repository, declared)
		return err
	})
	if err != nil {
		return Document{}, fmt.Errorf("could not get %s from the registry: %w", digest, err)
	}
	if int64(len(data)) != declared.Size {
		return Document{}, fmt.Errorf("the registry's description %s has another size than declared", digest)
	}
	if godigest.FromBytes(data).String() != digest {
		return Document{}, fmt.Errorf("the registry's description %s does not match its digest", digest)
	}
	mediaType, err := mediaTypeOf(data)
	if err != nil {
		return Document{}, fmt.Errorf("could not read the registry's description %s: %w", digest, err)
	}
	headerType, _, err := mime.ParseMediaType(contentType)
	if err != nil || types.MediaType(headerType) != mediaType {
		return Document{}, fmt.Errorf("the registry names the kind of %s differently than its content does", digest)
	}
	return Document{Digest: digest, MediaType: mediaType, Data: data}, nil
}

func (r *Client) manifestOrIndex(
	ctx context.Context, repository name.Repository, declared v1.Descriptor,
) (data []byte, contentType string, err error) {
	signedIn, err := transport.NewWithContext(
		ctx, repository.Registry, authn.Anonymous,
		transport.NewRetry(
			r.transport,
			transport.WithRetryPredicate(isRetriedRegistryFailure),
			transport.WithRetryBackoff(registryRetryBackoff),
			transport.WithRetryStatusCodes(retriedStatusCodes...),
		),
		[]string{repository.Scope(transport.PullScope)},
	)
	if err != nil {
		return nil, "", err
	}
	address := fmt.Sprintf(
		"%s://%s/v2/%s/manifests/%s",
		repository.Scheme(), repository.RegistryStr(), repository.RepositoryStr(), declared.Digest,
	)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, "", err
	}
	var accepted []string
	for _, mediaType := range slices.Concat(imagelayout.IndexMediaTypes, imagelayout.ManifestMediaTypes) {
		accepted = append(accepted, string(mediaType))
	}
	request.Header.Set("Accept", strings.Join(accepted, ","))
	answer, err := (&http.Client{Transport: signedIn}).Do(request)
	if err != nil {
		return nil, "", err
	}
	defer answer.Body.Close()
	if err := transport.CheckError(answer, http.StatusOK); err != nil {
		return nil, "", err
	}
	data, err = io.ReadAll(io.LimitReader(answer.Body, declared.Size+1))
	return data, answer.Header.Get("Content-Type"), err
}

func mediaTypeOf(data []byte) (types.MediaType, error) {
	var content struct {
		MediaType types.MediaType `json:"mediaType"`
		Manifests json.RawMessage `json:"manifests"`
	}
	if err := json.Unmarshal(data, &content); err != nil {
		return "", err
	}
	switch {
	case content.MediaType != "":
		return content.MediaType, nil
	case content.Manifests != nil:
		return types.OCIImageIndex, nil
	default:
		return types.OCIManifestSchema1, nil
	}
}

func (r *Client) describeParts(
	ctx context.Context, repository name.Repository, manifestData []byte, image *Image,
) error {
	manifest, err := v1.ParseManifest(bytes.NewReader(manifestData))
	if err != nil {
		return fmt.Errorf("could not read the image's manifest: %w", err)
	}
	if !slices.Contains(imagelayout.ConfigMediaTypes, manifest.Config.MediaType) {
		return fmt.Errorf("the image's settings are of a kind that is not taken: %s", manifest.Config.MediaType)
	}
	if len(manifest.Layers) > imagelayout.MostLayersOfAnImage {
		return fmt.Errorf("the image has more layers than are taken (%d)", imagelayout.MostLayersOfAnImage)
	}
	for _, part := range append([]v1.Descriptor{manifest.Config}, manifest.Layers...) {
		if !imagelayout.IsDigest(part.Digest.String()) || part.Size < 0 || len(part.URLs) > 0 {
			return errors.New("the image names a part that cannot be downloaded by its digest")
		}
	}
	for _, layer := range manifest.Layers {
		if !slices.Contains(imagelayout.LayerMediaTypes, layer.MediaType) {
			return fmt.Errorf("the image has a layer of a kind that is not taken: %s", layer.MediaType)
		}
	}
	image.Layers = manifest.Layers
	if image.Config, err = r.smallBlob(ctx, repository, manifest.Config); err != nil {
		return err
	}
	config, err := v1.ParseConfigFile(bytes.NewReader(image.Config.Data))
	if err != nil {
		return fmt.Errorf("could not read the image's settings: %w", err)
	}
	if len(config.RootFS.DiffIDs) != len(manifest.Layers) {
		return errors.New("the image's settings name another number of layers than its manifest")
	}
	for _, diffID := range config.RootFS.DiffIDs {
		image.DiffIDs = append(image.DiffIDs, diffID.String())
	}
	return nil
}

func (r *Client) smallBlob(
	ctx context.Context, repository name.Repository, part v1.Descriptor,
) (Document, error) {
	if part.Size > imagelayout.LargestDescription {
		return Document{}, fmt.Errorf("the part %s is larger than descriptions taken", part.Digest)
	}
	var data []byte
	err := r.call(ctx, documentDeadline, func(ctx context.Context) error {
		body, err := r.blobBody(ctx, repository, part)
		if err != nil {
			return err
		}
		defer body.Close()
		data, err = io.ReadAll(io.LimitReader(body, part.Size+1))
		return err
	})
	if err != nil {
		return Document{}, fmt.Errorf("could not download %s: %w", part.Digest, err)
	}
	if int64(len(data)) != part.Size {
		return Document{}, fmt.Errorf("the download of %s does not match its size", part.Digest)
	}
	return Document{Digest: part.Digest.String(), MediaType: part.MediaType, Data: data}, nil
}

func (r *Client) blobBody(
	ctx context.Context, repository name.Repository, part v1.Descriptor,
) (io.ReadCloser, error) {
	layer, err := remote.Layer(repository.Digest(part.Digest.String()), r.options(ctx)...)
	if err != nil {
		return nil, err
	}
	return layer.Compressed()
}

func (l *DownloadLimits) deadline(totalSize int64) time.Duration {
	if l == nil {
		return 0
	}
	seconds := totalSize / l.MinimumBytesPerSecond
	if seconds > int64((math.MaxInt64-l.GracePeriod)/time.Second) {
		return math.MaxInt64
	}
	return l.GracePeriod + time.Duration(seconds)*time.Second
}

func totalSizeOf(layers []v1.Descriptor) int64 {
	var total int64
	for _, layer := range layers {
		if layer.Size > math.MaxInt64-total {
			return math.MaxInt64
		}
		total += layer.Size
	}
	return total
}

func (r *Client) DownloadLayers(
	ctx context.Context, named reference.Named, layers []v1.Descriptor, fileOf func(v1.Descriptor) string,
) error {
	if len(layers) == 0 {
		return nil
	}
	repository, err := repositoryOf(named)
	if err != nil {
		return err
	}
	return r.call(ctx, r.limits.deadline(totalSizeOf(layers)), func(ctx context.Context) error {
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		pace := watchDownloadPace(ctx, stop, r.limits)
		for _, layer := range layers {
			if err := r.downloadLayer(ctx, repository, layer, fileOf(layer), pace); err != nil {
				return fmt.Errorf("could not download %s: %w", layer.Digest, pace.explain(err))
			}
		}
		return nil
	})
}

func (r *Client) downloadLayer(
	ctx context.Context, repository name.Repository, layer v1.Descriptor, file string, pace *downloadPace,
) error {
	body, err := r.blobBody(ctx, repository, layer)
	if err != nil {
		return err
	}
	defer body.Close()
	output, err := os.OpenFile(file, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSavingDownload, err)
	}
	defer output.Close()
	watched := progressReader{reader: body, progressed: pace.progressed}
	written, err := io.Copy(savingWriter{output}, io.LimitReader(watched, layer.Size+1))
	if err != nil {
		return err
	}
	if written != layer.Size {
		return errors.New("the download does not match its size")
	}
	if err := output.Sync(); err != nil {
		return fmt.Errorf("%w: %w", ErrSavingDownload, err)
	}
	return nil
}

type savingWriter struct {
	file *os.File
}

func (s savingWriter) Write(data []byte) (int, error) {
	count, err := s.file.Write(data)
	if err != nil {
		return count, fmt.Errorf("%w: %w", ErrSavingDownload, err)
	}
	return count, nil
}

type downloadPace struct {
	limits       *DownloadLimits
	startedAt    time.Time
	received     atomic.Int64
	lastProgress atomic.Int64
	failure      atomic.Pointer[error]
	stop         context.CancelFunc
}

func watchDownloadPace(ctx context.Context, stop context.CancelFunc, limits *DownloadLimits) *downloadPace {
	pace := &downloadPace{limits: limits, startedAt: time.Now(), stop: stop}
	pace.lastProgress.Store(pace.startedAt.UnixNano())
	if limits != nil {
		go pace.watch(ctx)
	}
	return pace
}

func (p *downloadPace) watch(ctx context.Context) {
	ticker := time.NewTicker(downloadCheckPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := p.problemAt(now); err != nil {
				p.failure.Store(&err)
				p.stop()
				return
			}
		}
	}
}

func (p *downloadPace) problemAt(now time.Time) error {
	if now.Sub(time.Unix(0, p.lastProgress.Load())) > p.limits.StallLimit {
		return errDownloadStalled
	}
	afterGracePeriod := now.Sub(p.startedAt) - p.limits.GracePeriod
	if afterGracePeriod > 0 &&
		float64(p.received.Load()) < afterGracePeriod.Seconds()*float64(p.limits.MinimumBytesPerSecond) {
		return errDownloadTooSlow
	}
	return nil
}

func (p *downloadPace) progressed(count int) {
	p.received.Add(int64(count))
	p.lastProgress.Store(time.Now().UnixNano())
}

func (p *downloadPace) explain(err error) error {
	if failure := p.failure.Load(); failure != nil {
		return *failure
	}
	return err
}

type progressReader struct {
	reader     io.Reader
	progressed func(count int)
}

func (p progressReader) Read(buffer []byte) (int, error) {
	count, err := p.reader.Read(buffer)
	if count > 0 {
		p.progressed(count)
	}
	return count, err
}
