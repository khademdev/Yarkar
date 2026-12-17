package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(name, "")
	}
}

func TestProxyFuncEnvironmentWins(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("HTTPS_PROXY", "http://env-proxy.example:3128")

	fn := proxyFunc("127.0.0.1:8080")
	req := &http.Request{URL: &url.URL{Scheme: "https", Host: "api.example.com"}}
	got, err := fn(req)
	if err != nil {
		t.Fatalf("proxyFunc: %v", err)
	}
	if got == nil || got.Host != "env-proxy.example:3128" {
		t.Errorf("proxy = %v, want env proxy env-proxy.example:3128", got)
	}

	// NO_PROXY alone also counts as env proxy configuration. The standard
	// library caches proxy env vars on first use, so only envProxyConfigured is
	// checked here; the actual NO_PROXY matching is net/http behavior.
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("NO_PROXY", "api.example.com")
	if !envProxyConfigured() {
		t.Error("envProxyConfigured() = false with NO_PROXY set, want true")
	}
	t.Setenv("NO_PROXY", "")
	if envProxyConfigured() {
		t.Error("envProxyConfigured() = true with all proxy env vars empty, want false")
	}
}

func TestProxyFuncInjectedSystemProxy(t *testing.T) {
	clearProxyEnv(t)
	cases := []struct {
		name        string
		systemProxy string
		rawURL      string
		want        string
	}{
		{name: "bare host port http", systemProxy: "127.0.0.1:8080", rawURL: "http://api.example.com/v1", want: "http://127.0.0.1:8080"},
		{name: "bare host port https", systemProxy: "127.0.0.1:8080", rawURL: "https://api.example.com/v1", want: "http://127.0.0.1:8080"},
		{name: "scheme map http", systemProxy: "http=127.0.0.1:8081;https=127.0.0.1:8443", rawURL: "http://api.example.com/v1", want: "http://127.0.0.1:8081"},
		{name: "scheme map https", systemProxy: "http=127.0.0.1:8081;https=127.0.0.1:8443", rawURL: "https://api.example.com/v1", want: "http://127.0.0.1:8443"},
		{name: "socks fallback", systemProxy: "socks=127.0.0.1:1080", rawURL: "https://api.example.com/v1", want: "socks5://127.0.0.1:1080"},
		{name: "https scheme not in map", systemProxy: "http=127.0.0.1:8081", rawURL: "https://api.example.com/v1", want: ""},
		{name: "loopback bypass", systemProxy: "127.0.0.1:8080", rawURL: "http://127.0.0.1:11434/v1", want: ""},
		{name: "localhost bypass", systemProxy: "127.0.0.1:8080", rawURL: "https://localhost:11434/v1", want: ""},
		{name: "ipv6 loopback bypass", systemProxy: "127.0.0.1:8080", rawURL: "http://[::1]:11434/v1", want: ""},
		{name: "malformed falls back to direct", systemProxy: "http://", rawURL: "https://api.example.com/v1", want: ""},
		{name: "empty system proxy", systemProxy: "", rawURL: "https://api.example.com/v1", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, tc.rawURL, nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			got, err := proxyFunc(tc.systemProxy)(req)
			if err != nil {
				t.Fatalf("proxyFunc: %v", err)
			}
			gotStr := ""
			if got != nil {
				gotStr = got.String()
			}
			if gotStr != tc.want {
				t.Errorf("proxy = %q, want %q", gotStr, tc.want)
			}
		})
	}
}

func TestProxyAuthHint(t *testing.T) {
	cases := []struct {
		name        string
		goos        string
		status      int
		systemProxy string
		envProxy    bool
		wantHint    bool
	}{
		{name: "windows 403 no proxy", goos: "windows", status: http.StatusForbidden, wantHint: true},
		{name: "windows 401 no proxy", goos: "windows", status: http.StatusUnauthorized, wantHint: true},
		{name: "windows 500 no hint", goos: "windows", status: http.StatusInternalServerError, wantHint: false},
		{name: "windows 403 with system proxy", goos: "windows", status: http.StatusForbidden, systemProxy: "127.0.0.1:8080", wantHint: false},
		{name: "windows 403 with env proxy", goos: "windows", status: http.StatusForbidden, envProxy: true, wantHint: false},
		{name: "linux 403 no hint", goos: "linux", status: http.StatusForbidden, wantHint: false},
		{name: "darwin 401 no hint", goos: "darwin", status: http.StatusUnauthorized, wantHint: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hint := proxyAuthHint(tc.goos, tc.status, tc.systemProxy, tc.envProxy)
			if tc.wantHint {
				if !strings.Contains(hint, "HTTPS_PROXY") || !strings.Contains(hint, "HTTP_PROXY") {
					t.Errorf("hint = %q, want proxy env var names", hint)
				}
			} else if hint != "" {
				t.Errorf("hint = %q, want empty", hint)
			}
		})
	}
}

func TestOpenAIUsesInjectedSystemProxy(t *testing.T) {
	clearProxyEnv(t)

	var proxyPath, proxyHost string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyPath = r.URL.String()
		proxyHost = r.Host
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"via proxy\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatalf("parse proxy URL: %v", err)
	}

	// Simulate a Windows system proxy value ("host:port") with an injected
	// transport, targeting a non-loopback provider URL.
	transport := newTransport(proxyURL.Host)
	p, err := NewOpenAI(OpenAIOptions{
		BaseURL:    "http://provider.invalid/v1",
		APIKey:     "sk-test",
		HTTPClient: &http.Client{Transport: transport},
	})
	if err != nil {
		t.Fatalf("NewOpenAI: %v", err)
	}
	stream, err := p.Stream(context.Background(), Request{Model: "m", Messages: []Message{{Role: RoleUser, Text: "hi"}}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	text, _, _, finish, err := ReadAll(context.Background(), stream)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if text != "via proxy" || finish != FinishStop {
		t.Errorf("text=%q finish=%q", text, finish)
	}
	if proxyPath != "http://provider.invalid/v1/chat/completions" {
		t.Errorf("proxy saw URL %q, want the absolute provider URL", proxyPath)
	}
	if proxyHost != "provider.invalid" {
		t.Errorf("proxy host = %q, want provider.invalid", proxyHost)
	}
}
