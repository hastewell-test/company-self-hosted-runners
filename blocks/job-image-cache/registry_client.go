package main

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
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/imagecache"

	"github.com/containerd/platforms"
	"github.com/distribution/reference"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/types"
	godigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	largestDocument               = 4 << 20
	documentDeadline              = 5 * time.Minute
	downloadGracePeriod           = 5 * time.Minute
	downloadMinimumBytesPerSecond = 256 << 10
	downloadStallLimit            = time.Minute
	downloadCheckPeriod           = 5 * time.Second
)

var (
	indexMediaTypes    = []types.MediaType{types.OCIImageIndex, types.DockerManifestList}
	manifestMediaTypes = []types.MediaType{types.OCIManifestSchema1, types.DockerManifestSchema2}
	configMediaTypes   = []types.MediaType{types.OCIConfigJSON, types.DockerConfigJSON}
	layerMediaTypes    = []types.MediaType{
		types.OCILayer, types.OCIUncompressedLayer, types.OCILayerZStd, types.DockerLayer,
	}
	registryRetryBackoff = remote.Backoff{Duration: time.Second, Factor: 3, Jitter: 0.1, Steps: 3}
	retriedStatusCodes   = []int{
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout,
	}
	errRegistrySkipped = errors.New("the registry timed out or asked to wait earlier in this pass")
	errDownloadStalled = errors.New("the download stopped making progress")
	errDownloadTooSlow = errors.New("the download is slower than the cache's lowest download speed")
)

type registryClient struct {
	transport         http.RoundTripper
	skippedRegistries map[string]bool
}

func newRegistryClient(transport http.RoundTripper) *registryClient {
	return &registryClient{transport: transport, skippedRegistries: map[string]bool{}}
}

func (r *registryClient) startPass() {
	r.skippedRegistries = map[string]bool{}
}

func (r *registryClient) skips(named reference.Named) bool {
	return r.skippedRegistries[reference.Domain(named)]
}

type document struct {
	digest    string
	mediaType types.MediaType
	data      []byte
}

type describedImage struct {
	name     reference.Named
	root     document
	manifest *document
	config   document
	layers   []v1.Descriptor
	diffIDs  []string
}

func (d describedImage) documents() []document {
	documents := []document{d.root}
	if d.manifest != nil {
		documents = append(documents, *d.manifest)
	}
	return append(documents, d.config)
}

func (d describedImage) image(wanted wantedImage) imagecache.Image {
	image := imagecache.Image{
		Name:      wanted.Name,
		Digest:    d.root.digest,
		MediaType: string(d.root.mediaType),
		Size:      int64(len(d.root.data)),
		Layers:    d.diffIDs,
		PulledAt:  wanted.PulledAt,
		LastUsed:  wanted.LastUse,
		Dockers:   wanted.Dockers,
	}
	for _, document := range d.documents() {
		image.Blobs = appendBlob(image.Blobs, imagecache.Blob{Digest: document.digest, Size: int64(len(document.data))})
	}
	for _, layer := range d.layers {
		image.Blobs = appendBlob(image.Blobs, imagecache.Blob{Digest: layer.Digest.String(), Size: layer.Size})
	}
	return image
}

func appendBlob(blobs []imagecache.Blob, blob imagecache.Blob) []imagecache.Blob {
	if slices.ContainsFunc(blobs, func(known imagecache.Blob) bool { return known.Digest == blob.Digest }) {
		return blobs
	}
	return append(blobs, blob)
}

func (r *registryClient) options(ctx context.Context) []remote.Option {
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

func (r *registryClient) call(
	ctx context.Context, named reference.Named, deadline time.Duration, ask func(context.Context) error,
) error {
	if r.skips(named) {
		return errRegistrySkipped
	}
	callCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	err := ask(callCtx)
	if err == nil || ctx.Err() != nil {
		return err
	}
	var answer *transport.Error
	switch {
	case errors.As(err, &answer) && answer.StatusCode == http.StatusTooManyRequests:
		r.skippedRegistries[reference.Domain(named)] = true
		return fmt.Errorf("the registry asks to wait (too many requests), so it is not asked again in this pass: %w", err)
	case errors.Is(callCtx.Err(), context.DeadlineExceeded) || errors.Is(err, errDownloadStalled) ||
		errors.Is(err, errDownloadTooSlow):
		r.skippedRegistries[reference.Domain(named)] = true
		return fmt.Errorf("the registry did not answer in time, so it is not asked again in this pass: %w", err)
	}
	return err
}

func (r *registryClient) servesUnderName(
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
	var served *v1.Descriptor
	err = r.call(ctx, named, documentDeadline, func(ctx context.Context) error {
		served, err = remote.Head(asked, r.options(ctx)...)
		return err
	})
	if err != nil {
		return v1.Descriptor{}, fmt.Errorf("could not ask the registry which image it serves under the name: %w", err)
	}
	if served.Digest.String() != digest {
		return v1.Descriptor{}, errors.New("the registry serves another image under its name now")
	}
	return *served, nil
}

func (r *registryClient) describe(ctx context.Context, named reference.Named, digest string) (describedImage, error) {
	image := describedImage{name: named}
	served, err := r.servesUnderName(ctx, named, digest)
	if err != nil {
		return image, err
	}
	repository, err := repositoryOf(named)
	if err != nil {
		return image, err
	}
	if image.root, err = r.document(ctx, named, repository, served); err != nil {
		return image, err
	}
	manifest := image.root
	if slices.Contains(indexMediaTypes, image.root.mediaType) {
		chosen, err := manifestForThisPlatform(image.root.data)
		if err != nil {
			return image, err
		}
		if manifest, err = r.document(ctx, named, repository, chosen); err != nil {
			return image, err
		}
		if manifest.mediaType != chosen.MediaType {
			return image, errors.New("the image's index describes its platform's manifest differently than it is")
		}
		image.manifest = &manifest
	}
	if !slices.Contains(manifestMediaTypes, manifest.mediaType) {
		return image, fmt.Errorf("the image is of a kind the cache does not take: %s", manifest.mediaType)
	}
	return image, r.describeParts(ctx, named, repository, manifest.data, &image)
}

func (r *registryClient) document(
	ctx context.Context, named reference.Named, repository name.Repository, declared v1.Descriptor,
) (document, error) {
	digest := declared.Digest.String()
	if !imagecache.IsDigest(digest) {
		return document{}, fmt.Errorf("the registry's description %s is not named by a digest the cache takes", digest)
	}
	if declared.Size < 0 || declared.Size > largestDocument {
		return document{}, fmt.Errorf("the registry's description %s is larger than the cache takes", digest)
	}
	var data []byte
	var contentType string
	err := r.call(ctx, named, documentDeadline, func(ctx context.Context) error {
		var err error
		data, contentType, err = r.manifestOrIndex(ctx, repository, declared)
		return err
	})
	if err != nil {
		return document{}, fmt.Errorf("could not get %s from the registry: %w", digest, err)
	}
	if int64(len(data)) != declared.Size {
		return document{}, fmt.Errorf("the registry's description %s has another size than declared", digest)
	}
	if godigest.FromBytes(data).String() != digest {
		return document{}, fmt.Errorf("the registry's description %s does not match its digest", digest)
	}
	mediaType, err := mediaTypeOf(data)
	if err != nil {
		return document{}, fmt.Errorf("could not read the registry's description %s: %w", digest, err)
	}
	headerType, _, err := mime.ParseMediaType(contentType)
	if err != nil || types.MediaType(headerType) != mediaType {
		return document{}, fmt.Errorf("the registry names the kind of %s differently than its content does", digest)
	}
	return document{digest: digest, mediaType: mediaType, data: data}, nil
}

func (r *registryClient) manifestOrIndex(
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
	for _, mediaType := range slices.Concat(indexMediaTypes, manifestMediaTypes) {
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

func manifestForThisPlatform(indexData []byte) (v1.Descriptor, error) {
	index, err := v1.ParseIndexManifest(bytes.NewReader(indexData))
	if err != nil {
		return v1.Descriptor{}, fmt.Errorf("could not read the image's index: %w", err)
	}
	thisPlatform := platforms.Only(platforms.DefaultSpec())
	var matching []v1.Descriptor
	for _, manifest := range index.Manifests {
		if manifest.Platform != nil && thisPlatform.Match(ociPlatform(*manifest.Platform)) &&
			slices.Contains(manifestMediaTypes, manifest.MediaType) {
			matching = append(matching, manifest)
		}
	}
	if len(matching) == 0 {
		return v1.Descriptor{}, errors.New("the image has no version for this machine's platform")
	}
	slices.SortStableFunc(matching, func(a, b v1.Descriptor) int {
		switch {
		case thisPlatform.Less(ociPlatform(*a.Platform), ociPlatform(*b.Platform)):
			return -1
		case thisPlatform.Less(ociPlatform(*b.Platform), ociPlatform(*a.Platform)):
			return 1
		}
		return 0
	})
	return matching[0], nil
}

func ociPlatform(platform v1.Platform) ocispec.Platform {
	return ocispec.Platform{
		Architecture: platform.Architecture,
		OS:           platform.OS,
		OSVersion:    platform.OSVersion,
		OSFeatures:   platform.OSFeatures,
		Variant:      platform.Variant,
	}
}

func (r *registryClient) describeParts(
	ctx context.Context, named reference.Named, repository name.Repository, manifestData []byte, image *describedImage,
) error {
	manifest, err := v1.ParseManifest(bytes.NewReader(manifestData))
	if err != nil {
		return fmt.Errorf("could not read the image's manifest: %w", err)
	}
	if !slices.Contains(configMediaTypes, manifest.Config.MediaType) {
		return fmt.Errorf("the image's settings are of a kind the cache does not take: %s", manifest.Config.MediaType)
	}
	if len(manifest.Layers) > imagecache.MostLayersOfAnImage {
		return fmt.Errorf("the image has more layers than the cache takes (%d)", imagecache.MostLayersOfAnImage)
	}
	for _, part := range append([]v1.Descriptor{manifest.Config}, manifest.Layers...) {
		if !imagecache.IsDigest(part.Digest.String()) || part.Size < 0 || len(part.URLs) > 0 {
			return errors.New("the image names a part that the cache cannot download by its digest")
		}
	}
	for _, layer := range manifest.Layers {
		if !slices.Contains(layerMediaTypes, layer.MediaType) {
			return fmt.Errorf("the image has a layer of a kind the cache does not take: %s", layer.MediaType)
		}
	}
	image.layers = manifest.Layers
	if image.config, err = r.smallBlob(ctx, named, repository, manifest.Config); err != nil {
		return err
	}
	config, err := v1.ParseConfigFile(bytes.NewReader(image.config.data))
	if err != nil {
		return fmt.Errorf("could not read the image's settings: %w", err)
	}
	if len(config.RootFS.DiffIDs) != len(manifest.Layers) {
		return errors.New("the image's settings name another number of layers than its manifest")
	}
	for _, diffID := range config.RootFS.DiffIDs {
		image.diffIDs = append(image.diffIDs, diffID.String())
	}
	return nil
}

func (r *registryClient) smallBlob(
	ctx context.Context, named reference.Named, repository name.Repository, part v1.Descriptor,
) (document, error) {
	if part.Size > largestDocument {
		return document{}, fmt.Errorf("the part %s is larger than the cache takes", part.Digest)
	}
	var data []byte
	err := r.call(ctx, named, documentDeadline, func(ctx context.Context) error {
		body, err := r.blobBody(ctx, repository, part)
		if err != nil {
			return err
		}
		defer body.Close()
		data, err = io.ReadAll(io.LimitReader(body, part.Size+1))
		return err
	})
	if err != nil {
		return document{}, fmt.Errorf("could not download %s: %w", part.Digest, err)
	}
	if int64(len(data)) != part.Size {
		return document{}, fmt.Errorf("the download of %s does not match its size", part.Digest)
	}
	return document{digest: part.Digest.String(), mediaType: part.MediaType, data: data}, nil
}

func (r *registryClient) blobBody(
	ctx context.Context, repository name.Repository, part v1.Descriptor,
) (io.ReadCloser, error) {
	layer, err := remote.Layer(repository.Digest(part.Digest.String()), r.options(ctx)...)
	if err != nil {
		return nil, err
	}
	return layer.Compressed()
}

func downloadDeadline(totalSize int64) time.Duration {
	seconds := totalSize / downloadMinimumBytesPerSecond
	if seconds > int64((math.MaxInt64-downloadGracePeriod)/time.Second) {
		return math.MaxInt64
	}
	return downloadGracePeriod + time.Duration(seconds)*time.Second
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

func (r *registryClient) downloadLayers(
	ctx context.Context, named reference.Named, layers []v1.Descriptor, fileOf func(v1.Descriptor) string,
) error {
	if len(layers) == 0 {
		return nil
	}
	repository, err := repositoryOf(named)
	if err != nil {
		return err
	}
	return r.call(ctx, named, downloadDeadline(totalSizeOf(layers)), func(ctx context.Context) error {
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		pace := watchDownloadPace(ctx, stop)
		for _, layer := range layers {
			if err := r.downloadLayer(ctx, repository, layer, fileOf(layer), pace); err != nil {
				return fmt.Errorf("could not download %s: %w", layer.Digest, pace.explain(err))
			}
		}
		return nil
	})
}

func (r *registryClient) downloadLayer(
	ctx context.Context, repository name.Repository, layer v1.Descriptor, file string, pace *downloadPace,
) error {
	body, err := r.blobBody(ctx, repository, layer)
	if err != nil {
		return err
	}
	defer body.Close()
	output, err := os.OpenFile(file, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer output.Close()
	watched := progressReader{reader: body, progressed: pace.progressed}
	written, err := io.Copy(output, io.LimitReader(watched, layer.Size+1))
	if err != nil {
		return err
	}
	if written != layer.Size {
		return errors.New("the download does not match its size")
	}
	return output.Sync()
}

type downloadPace struct {
	startedAt    time.Time
	received     atomic.Int64
	lastProgress atomic.Int64
	failure      atomic.Pointer[error]
	stop         context.CancelFunc
}

func watchDownloadPace(ctx context.Context, stop context.CancelFunc) *downloadPace {
	pace := &downloadPace{startedAt: time.Now(), stop: stop}
	pace.lastProgress.Store(pace.startedAt.UnixNano())
	go pace.watch(ctx)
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
	if now.Sub(time.Unix(0, p.lastProgress.Load())) > downloadStallLimit {
		return errDownloadStalled
	}
	afterGracePeriod := now.Sub(p.startedAt) - downloadGracePeriod
	if afterGracePeriod > 0 && float64(p.received.Load()) < afterGracePeriod.Seconds()*downloadMinimumBytesPerSecond {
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
