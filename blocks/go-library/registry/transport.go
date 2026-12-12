package registry

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"time"
)

const (
	connectTimeout        = 30 * time.Second
	registryAnswerTimeout = time.Minute
)

type onlyHTTPS struct {
	next http.RoundTripper
}

func (t onlyHTTPS) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Scheme != "https" {
		return nil, errors.New("the registry sends to an address that is not an HTTPS address")
	}
	return t.next.RoundTrip(request)
}

func newTransport(localNetwork []netip.Prefix) http.RoundTripper {
	return onlyHTTPS{&http.Transport{
		DialContext: (&net.Dialer{
			Timeout: connectTimeout,
			Control: func(_, address string, _ syscall.RawConn) error {
				return refuseAddressThatIsNotPublic(address, localNetwork)
			},
		}).DialContext,
		TLSHandshakeTimeout:   connectTimeout,
		ResponseHeaderTimeout: registryAnswerTimeout,
		IdleConnTimeout:       registryAnswerTimeout,
		ForceAttemptHTTP2:     true,
	}}
}

func ReadLocalNetwork(file string) ([]netip.Prefix, error) {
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
		return notPublicAddress{addressAndPort.Addr()}
	}
	return nil
}

type notPublicAddress struct {
	address netip.Addr
}

func (n notPublicAddress) Error() string {
	return fmt.Sprintf("%s is not a public address", n.address)
}
