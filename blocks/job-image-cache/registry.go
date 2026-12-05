package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const mostRedirects = 5

func newRegistryClient(localNetwork []netip.Prefix) *http.Client {
	return &http.Client{
		Timeout: time.Minute,
		Transport: &http.Transport{
			DialContext: (&net.Dialer{
				Timeout: 30 * time.Second,
				Control: func(_, address string, _ syscall.RawConn) error {
					return refuseAddressThatIsNotPublic(address, localNetwork)
				},
			}).DialContext,
			TLSHandshakeTimeout: 30 * time.Second,
		},
		CheckRedirect: func(request *http.Request, earlier []*http.Request) error {
			if request.URL.Scheme != "https" {
				return errors.New("the registry sends to an address that is not an HTTPS address")
			}
			if len(earlier) >= mostRedirects {
				return errors.New("the registry sends from address to address too often")
			}
			return nil
		},
	}
}

func readAddressRanges(file string) ([]netip.Prefix, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("could not read the local network address ranges: %w", err)
	}
	var addressRanges []netip.Prefix
	for _, text := range strings.Fields(string(data)) {
		addressRange, err := netip.ParsePrefix(text)
		if err != nil {
			return nil, fmt.Errorf("could not read the local network address range %q: %w", text, err)
		}
		addressRanges = append(addressRanges, addressRange)
	}
	return addressRanges, nil
}

func isPublicAddress(address netip.Addr, localNetwork []netip.Prefix) bool {
	address = address.Unmap()
	if !address.IsValid() || address.IsLoopback() {
		return false
	}
	for _, addressRange := range localNetwork {
		if addressRange.Contains(address) {
			return false
		}
	}
	return true
}

func refuseAddressThatIsNotPublic(address string, localNetwork []netip.Prefix) error {
	addressAndPort, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("could not read the address %s: %w", address, err)
	}
	if !isPublicAddress(addressAndPort.Addr(), localNetwork) {
		return fmt.Errorf("%s is not a public address", addressAndPort.Addr())
	}
	return nil
}

var manifestMediaTypes = []string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}

func servedWithoutSigningIn(
	ctx context.Context, registryClient *http.Client, registry, repository, tag, digest, mediaType string,
) error {
	host := registry
	if host == "docker.io" {
		host = "registry-1.docker.io"
	}
	inRegistry := registryRepository{
		client:     registryClient,
		host:       host,
		repository: repository,
		accept:     strings.Join(append([]string{mediaType}, manifestMediaTypes...), ", "),
	}
	served, err := inRegistry.servedDigest(ctx, digest)
	if err != nil {
		return err
	}
	if served != "" && served != digest {
		return fmt.Errorf("the registry serves another image under its digest")
	}
	if tag == "" {
		return nil
	}
	served, err = inRegistry.servedDigest(ctx, tag)
	if err != nil {
		return err
	}
	if served != digest {
		return fmt.Errorf("the registry serves another image under its name")
	}
	return nil
}

type registryRepository struct {
	client     *http.Client
	host       string
	repository string
	accept     string
	token      string
}

func (r *registryRepository) servedDigest(ctx context.Context, reference string) (string, error) {
	response, err := r.headManifest(ctx, reference)
	if err != nil {
		return "", err
	}
	if response.StatusCode == http.StatusUnauthorized && r.token == "" {
		if r.token, err = r.anonymousToken(ctx, response.Header.Get("WWW-Authenticate")); err != nil {
			return "", err
		}
		if response, err = r.headManifest(ctx, reference); err != nil {
			return "", err
		}
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the registry does not serve it without signing in (it answered %s)", response.Status)
	}
	return response.Header.Get("Docker-Content-Digest"), nil
}

func (r *registryRepository) headManifest(ctx context.Context, reference string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(
		ctx, http.MethodHead, "https://"+r.host+"/v2/"+r.repository+"/manifests/"+reference, nil,
	)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", r.accept)
	if r.token != "" {
		request.Header.Set("Authorization", "Bearer "+r.token)
	}
	response, err := r.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("could not ask the registry: %w", err)
	}
	response.Body.Close()
	return response, nil
}

func (r *registryRepository) anonymousToken(ctx context.Context, challenge string) (string, error) {
	scheme, parameters, _ := strings.Cut(challenge, " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return "", fmt.Errorf("the registry asks for signing in")
	}
	values := map[string]string{}
	for _, match := range regexp.MustCompile(`(\w+)="([^"]*)"`).FindAllStringSubmatch(parameters, -1) {
		values[match[1]] = match[2]
	}
	if values["realm"] == "" {
		return "", fmt.Errorf("the registry gave no address for a token")
	}
	realm, err := url.Parse(values["realm"])
	if err != nil || realm.Scheme != "https" || realm.Host == "" {
		return "", fmt.Errorf("the registry gave an address for a token that is not an HTTPS address")
	}
	query := realm.Query()
	query.Set("scope", "repository:"+r.repository+":pull")
	if values["service"] != "" {
		query.Set("service", values["service"])
	}
	realm.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return "", err
	}
	response, err := r.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("could not ask the registry for a token: %w", err)
	}
	defer response.Body.Close()
	var tokenAnswer struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&tokenAnswer) != nil {
		return "", fmt.Errorf("the registry gave no token without signing in (it answered %s)", response.Status)
	}
	if tokenAnswer.Token != "" {
		return tokenAnswer.Token, nil
	}
	return tokenAnswer.AccessToken, nil
}
