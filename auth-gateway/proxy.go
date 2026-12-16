package main

import (
	"encoding/base64"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

// NewReverseProxy builds an httputil.ReverseProxy targeting the internal loopback Selkies server.
// It supports full-duplex WebSocket upgrades (FlushInterval: -1), preserves original Host/Origin
// and WebSocket headers, forwards validated X-Forwarded-* headers, strips client Authorization and
// gateway cookies while preserving non-gateway cookies (such as selkies_socket), and injects the
// internal Basic Auth header.
func NewReverseProxy(cfg *Config, logger *log.Logger) (*httputil.ReverseProxy, error) {
	if logger == nil {
		logger = log.Default()
	}
	target, err := url.Parse(cfg.UpstreamURL)
	if err != nil || target.Scheme == "" || target.Host == "" {
		return nil, errors.New("invalid upstream URL")
	}
	// Ensure empty target path so SetURL forwards incoming paths unmodified.
	target.Path = ""
	target.RawPath = ""

	var internalBasicAuth string
	if cfg.InternalPassword != "" {
		creds := cfg.InternalUser + ":" + cfg.InternalPassword
		internalBasicAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte(creds))
	}

	transport := &http.Transport{
		Proxy: nil, // Never route loopback upstream traffic through HTTP_PROXY/ALL_PROXY.
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		ErrorLog:      logger,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			// Preserve original Host so Selkies Origin == Host same-origin checks pass.
			pr.Out.Host = pr.In.Host

			// Forward X-Forwarded-For/Proto/Host, preserving validated outer proxy headers.
			if priorXFF := validForwardedFor(pr.In.Header.Values("X-Forwarded-For")); priorXFF != "" {
				pr.Out.Header.Set("X-Forwarded-For", priorXFF)
			}
			pr.SetXForwarded()
			if proto := validForwardedProto(pr.In.Header.Get("X-Forwarded-Proto")); proto != "" {
				pr.Out.Header.Set("X-Forwarded-Proto", proto)
			}
			if host := validForwardedHost(pr.In.Header.Get("X-Forwarded-Host")); host != "" {
				pr.Out.Header.Set("X-Forwarded-Host", host)
			}

			// Strip client Authorization and gateway cookies; keep other cookies (e.g. selkies_socket).
			pr.Out.Header.Del("Authorization")
			filterGatewayCookies(pr.Out.Header)
			if internalBasicAuth != "" {
				pr.Out.Header.Set("Authorization", internalBasicAuth)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			// Log only path (without query) and sanitized error; never log headers/cookies/tokens.
			logger.Printf("auth-gateway: upstream proxy error method=%s path=%s: %s", r.Method, r.URL.Path, sanitizeNetworkError(err))
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			http.Error(w, "Bad Gateway", http.StatusBadGateway)
		},
	}

	return proxy, nil
}

// filterGatewayCookies removes wechat_selkies_session and wechat_selkies_oauth from the
// outgoing Cookie header while leaving all other cookies (e.g. selkies_socket) untouched.
func filterGatewayCookies(headers http.Header) {
	rawValues := headers.Values("Cookie")
	if len(rawValues) == 0 {
		return
	}
	var kept []string
	for _, raw := range rawValues {
		for _, part := range strings.Split(raw, ";") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			name, _, ok := strings.Cut(trimmed, "=")
			if !ok {
				kept = append(kept, trimmed)
				continue
			}
			name = strings.TrimSpace(name)
			if name == SessionCookieName || name == OAuthCookieName {
				continue
			}
			kept = append(kept, trimmed)
		}
	}
	headers.Del("Cookie")
	if len(kept) > 0 {
		headers.Set("Cookie", strings.Join(kept, "; "))
	}
}

func validForwardedFor(values []string) string {
	var ips []string
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			trimmed := strings.TrimSpace(part)
			if ip := net.ParseIP(trimmed); ip != nil {
				ips = append(ips, ip.String())
			}
		}
	}
	return strings.Join(ips, ", ")
}
