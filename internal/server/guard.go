package server

import (
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type hostPolicyMode int

const (
	hostPolicyWildcard hostPolicyMode = iota
	hostPolicyLoopback
	hostPolicySpecific
)

type hostPolicy struct {
	mode hostPolicyMode
	host string
	ip   net.IP
	port int
}

func parseHostPolicy(listenAddr string) (hostPolicy, error) {
	host, portText, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return hostPolicy{}, fmt.Errorf("server: invalid listen address %q: %w", listenAddr, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return hostPolicy{}, fmt.Errorf("server: invalid listen address %q: port must be 1-65535", listenAddr)
	}
	trimmed := strings.Trim(host, "[]")
	if trimmed == "" {
		return hostPolicy{mode: hostPolicyWildcard, port: port}, nil
	}
	if ip := net.ParseIP(trimmed); ip != nil {
		if ip.IsUnspecified() {
			return hostPolicy{mode: hostPolicyWildcard, port: port}, nil
		}
		if ip.IsLoopback() {
			return hostPolicy{mode: hostPolicyLoopback, port: port}, nil
		}
		return hostPolicy{mode: hostPolicySpecific, ip: ip, port: port}, nil
	}
	if strings.EqualFold(trimmed, "localhost") {
		return hostPolicy{mode: hostPolicyLoopback, port: port}, nil
	}
	return hostPolicy{mode: hostPolicySpecific, host: strings.ToLower(trimmed), port: port}, nil
}

func (p hostPolicy) allows(hostHeader string) bool {
	if hostHeader == "" {
		return false
	}
	host, portText, err := net.SplitHostPort(hostHeader)
	if err != nil {
		return false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port != p.port {
		return false
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return false
	}
	switch p.mode {
	case hostPolicyWildcard:
		return true
	case hostPolicyLoopback:
		if strings.EqualFold(host, "localhost") {
			return true
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	default:
		if p.ip != nil {
			ip := net.ParseIP(host)
			return ip != nil && ip.Equal(p.ip)
		}
		return strings.EqualFold(host, p.host)
	}
}

func isStateChangingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}

func isJSONContentType(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(raw)
	return err == nil && mediaType == "application/json"
}

func originMatchesHost(origin, host string) bool {
	if strings.EqualFold(strings.TrimSpace(origin), "null") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.Host != "" && strings.EqualFold(u.Host, host)
}

func checkBrowserOrigin(r *http.Request) error {
	origins := r.Header.Values("Origin")
	if len(origins) > 0 {
		if len(origins) != 1 || !originMatchesHost(origins[0], r.Host) {
			return errors.New("cross-origin request rejected")
		}
	}
	sites := r.Header.Values("Sec-Fetch-Site")
	if len(sites) > 0 {
		if len(sites) != 1 {
			return errors.New("cross-site request rejected")
		}
		switch strings.ToLower(strings.TrimSpace(sites[0])) {
		case "same-origin", "same-site", "none":
		default:
			return errors.New("cross-site request rejected")
		}
	}
	return nil
}

func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hosts.allows(r.Host) {
			writePlainText(w, http.StatusMisdirectedRequest, "invalid Host header")
			return
		}
		if err := checkBrowserOrigin(r); err != nil {
			writePlainText(w, http.StatusForbidden, err.Error())
			return
		}
		if isStateChangingMethod(r.Method) && strings.HasPrefix(r.URL.Path, "/api/") && !isJSONContentType(r.Header.Get("Content-Type")) {
			writePlainText(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return
		}
		next.ServeHTTP(w, r)
	})
}
