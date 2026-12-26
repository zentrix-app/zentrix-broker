package service

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	guardedTimeout   = 2 * time.Minute
	maxRedirects     = 3
	guardedMaxHeader = 1 << 20
)

// blockedPrefixes are special-purpose ranges netip.Addr has no method for.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}

// globalIPv6 is the only public unicast range; NAT64 and other embedded-IPv4 forms fall outside it.
var globalIPv6 = netip.MustParsePrefix("2000::/3")

// ValidateGuardedURL checks a statement URL; local also allows http. Its errors never quote the URL.
func ValidateGuardedURL(u *url.URL, local bool) error {
	if u.Scheme != "https" && !(local && u.Scheme == "http") {
		return errors.New("statement url must be https")
	}
	if u.User != nil {
		return errors.New("statement url must not contain credentials")
	}
	if u.Fragment != "" {
		return errors.New("statement url must not contain a fragment")
	}
	_, err := urlOrigin(u)
	return err
}

// urlOrigin returns the scheme, host and port u connects to, or an error when the spelling is ambiguous.
func urlOrigin(u *url.URL) (string, error) {
	port := map[string]string{"https": "443", "http": "80"}[u.Scheme]
	host := strings.ToLower(u.Hostname())
	if port == "" || u.Opaque != "" || host == "" {
		return "", errors.New("statement url must be an absolute http(s) url")
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		host = ip.String()
	} else if err := checkHostName(u.Hostname()); err != nil {
		return "", err
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 || strconv.FormatUint(n, 10) != p {
			return "", errors.New("statement url has an invalid port")
		}
		port = p
	}
	return u.Scheme + "://" + net.JoinHostPort(host, port), nil
}

func checkHostName(host string) error {
	for _, c := range []byte(host) {
		switch {
		case c >= 0x80:
			// net/http would dial an xn-- name that differs from the text shown to the admin.
			return errors.New("statement url must use an ascii host; write international domains in punycode (xn--...)")
		case (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '.' && c != '_':
			return errors.New("statement url has an invalid host")
		}
	}
	return nil
}

// checkRedirect keeps the bearer token on the origin it was issued for; net/http would forward it to other ports and subdomains.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return errors.New("too many redirects")
	}
	if err := ValidateGuardedURL(req.URL, true); err != nil {
		return fmt.Errorf("redirect refused: %w", err)
	}
	from, err := urlOrigin(via[0].URL)
	if err != nil {
		return err
	}
	if to, err := urlOrigin(req.URL); err != nil || to != from {
		return errors.New("redirect to another scheme, host or port refused")
	}
	return nil
}

// NewGuardedClient returns a client that reaches only public addresses (plus loopback when local).
func NewGuardedClient(local bool) *http.Client {
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		// Runs on the resolved address of every connection, so DNS rebinding cannot bypass it.
		Control: func(_, address string, _ syscall.RawConn) error {
			return checkDialAddress(address, local)
		},
	}
	return &http.Client{
		Timeout: guardedTimeout,
		Transport: &http.Transport{
			// A proxy would resolve the host itself and defeat the address check.
			Proxy:                  nil,
			DialContext:            dialer.DialContext,
			ForceAttemptHTTP2:      true,
			TLSHandshakeTimeout:    10 * time.Second,
			ResponseHeaderTimeout:  time.Minute,
			IdleConnTimeout:        30 * time.Second,
			MaxResponseHeaderBytes: guardedMaxHeader,
		},
		CheckRedirect: checkRedirect,
	}
}

// newPlainClient fetches env sources, whose addresses are trusted; redirects are still confined.
func newPlainClient() *http.Client {
	return &http.Client{Timeout: guardedTimeout, CheckRedirect: checkRedirect}
}

func checkDialAddress(address string, local bool) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("refused address %q", address)
	}
	ip := ap.Addr().Unmap().WithZone("")
	if local && ip.IsLoopback() {
		return nil
	}
	if !isPublicAddr(ip) {
		return fmt.Errorf("refused non-public address %s", ip)
	}
	return nil
}

func isPublicAddr(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !globalIPv6.Contains(ip)) {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
