// Package guardedhttp provides direct HTTP fetches of untrusted public URLs.
package guardedhttp

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// Control runs after DNS resolution for each candidate socket, including retries.
func checkAddress(_, address string, _ syscall.RawConn) error {
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := endpoint.Addr().Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return errors.New("non-public destination")
	}
	return nil
}

// No environment proxy: the checked socket must connect to the target itself.
var direct = &http.Transport{
	DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: checkAddress}).DialContext,
	ForceAttemptHTTP2:     true,
	MaxIdleConns:          100,
	IdleConnTimeout:       90 * time.Second,
	TLSHandshakeTimeout:   10 * time.Second,
	ExpectContinueTimeout: time.Second,
}

type publicTransport struct{}

func (publicTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := ValidateURL(req.URL); err != nil {
		return nil, err
	}
	for key := range req.Header {
		switch strings.ToLower(key) {
		case "authorization", "proxy-authorization", "cookie":
			return nil, errors.New("credentials not allowed")
		}
	}
	return direct.RoundTrip(req)
}

// ValidateURL also guards URLs before passing them to a third-party gateway.
func ValidateURL(u *url.URL) error {
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return errors.New("expected HTTP(S) URL without credentials")
	}
	return nil
}

// NewClient applies an optional additional policy to every redirect target.
func NewClient(timeout time.Duration, redirect func(*url.URL) error) *http.Client {
	return &http.Client{Timeout: timeout, Transport: publicTransport{}, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many redirects")
		}
		if err := ValidateURL(req.URL); err != nil {
			return err
		}
		req.Header.Del("Referer")
		if redirect != nil {
			return redirect(req.URL)
		}
		return nil
	}}
}
