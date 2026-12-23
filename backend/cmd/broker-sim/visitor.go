package main

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

const unknownVisitor = "Không xác định"

type uaRule struct{ token, name string }

// Order matters: Edge, Opera and Cốc Cốc also say "Chrome", and Chrome also says "Safari".
var (
	browserRules = []uaRule{
		{"Edg", "Edge"}, {"OPR/", "Opera"}, {"coc_coc_browser", "Cốc Cốc"}, {"SamsungBrowser", "Samsung Internet"},
		{"FxiOS", "Firefox"}, {"Firefox/", "Firefox"}, {"CriOS", "Chrome"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"},
	}
	systemRules = []uaRule{
		{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"Windows", "Windows"},
		{"Mac OS X", "macOS"}, {"CrOS", "ChromeOS"}, {"Linux", "Linux"},
	}
)

func matchUA(ua string, rules []uaRule) string {
	for _, r := range rules {
		if strings.Contains(ua, r.token) {
			return r.name
		}
	}
	return ""
}

// deviceName describes a User-Agent with fixed names only, so its raw text never reaches an email.
func deviceName(ua string) string {
	browser, system := matchUA(ua, browserRules), matchUA(ua, systemRules)
	switch {
	case browser != "" && system != "":
		return browser + " trên " + system
	case browser+system != "":
		return browser + system
	}
	return unknownVisitor
}

// visitorIP trusts CF-Connecting-IP because the server only listens on loopback, behind Cloudflare.
func visitorIP(r *http.Request) string {
	if ip, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); err == nil && ip.Zone() == "" {
		return ip.Unmap().String()
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return unknownVisitor
}
