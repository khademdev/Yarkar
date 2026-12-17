package provider

import (
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
)

// newTransport builds the HTTP transport used by the OpenAI-compatible
// provider. Proxy selection order:
//
//  1. HTTP_PROXY / HTTPS_PROXY / NO_PROXY environment variables when any is set.
//  2. On Windows, when no proxy environment variable is set, the system proxy
//     from Internet Settings (ProxyEnable=1, ProxyServer).
//  3. A direct connection.
//
// Loopback targets always bypass the proxy so local providers keep working.
func newTransport(systemProxy string) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = proxyFunc(systemProxy)
	return tr
}

// proxyFunc returns the proxy selector for one system proxy value. The value
// is injected so tests can exercise Windows system proxy behavior on any OS.
func proxyFunc(systemProxy string) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if envProxyConfigured() {
			return http.ProxyFromEnvironment(req)
		}
		if req.URL == nil || isLoopbackHost(req.URL.Hostname()) {
			return nil, nil
		}
		if systemProxy == "" {
			return nil, nil
		}
		return parseSystemProxy(systemProxy, req.URL.Scheme), nil
	}
}

// envProxyConfigured reports whether any Go proxy environment variable is set
// to a non-empty value.
func envProxyConfigured() bool {
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy"} {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return true
		}
	}
	return false
}

func isLoopbackHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// parseSystemProxy converts a Windows ProxyServer value into a proxy URL for
// the request scheme. Accepted forms:
//
//	127.0.0.1:8080
//	http=127.0.0.1:8080;https=127.0.0.1:8443
//	socks=127.0.0.1:1080
//
// The Windows ProxyOverride list is not applied; loopback bypass is handled
// separately. A malformed value falls back to a direct connection.
func parseSystemProxy(value, scheme string) *url.URL {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	var chosen, socks string
	if strings.Contains(value, "=") {
		for _, part := range strings.Split(value, ";") {
			key, val, ok := strings.Cut(strings.TrimSpace(part), "=")
			if !ok {
				continue
			}
			val = strings.TrimSpace(val)
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "http":
				if scheme == "http" && val != "" {
					chosen = val
				}
			case "https":
				if scheme == "https" && val != "" {
					chosen = val
				}
			case "socks":
				if val != "" {
					socks = val
				}
			}
		}
	} else {
		chosen = value
	}
	forceSocks := false
	if chosen == "" && socks != "" {
		chosen = socks
		forceSocks = true
	}
	if chosen == "" {
		return nil
	}
	raw := chosen
	if !strings.Contains(raw, "://") {
		if forceSocks {
			raw = "socks5://" + raw
		} else {
			raw = "http://" + raw
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil
	}
	return u
}

// proxyAuthHint returns a hint appended to 401/403 provider errors on Windows
// when no proxy is configured: direct connections can be blocked by a
// security policy that requires the local system proxy. The parameters are
// injected for tests.
func proxyAuthHint(goos string, status int, systemProxy string, envProxy bool) string {
	if goos != "windows" || (status != http.StatusUnauthorized && status != http.StatusForbidden) {
		return ""
	}
	if envProxy || strings.TrimSpace(systemProxy) != "" {
		return ""
	}
	return " (on Windows this can happen when the provider requires the system proxy; set HTTPS_PROXY or HTTP_PROXY to your proxy URL)"
}

// currentAuthProxyHint applies proxyAuthHint with the real platform state.
func currentAuthProxyHint(status int) string {
	return proxyAuthHint(runtime.GOOS, status, platformSystemProxy(), envProxyConfigured())
}
