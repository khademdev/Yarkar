//go:build windows

package provider

import "testing"

// TestPlatformSystemProxyReadsRegistry checks that reading the Windows
// Internet Settings registry does not fail and returns a parseable value when
// a proxy is enabled on the machine. The exact value depends on the machine,
// so an empty result is allowed (no system proxy configured) and the injected
// value tests cover the parsing itself.
func TestPlatformSystemProxyReadsRegistry(t *testing.T) {
	value := platformSystemProxy()
	t.Logf("platformSystemProxy() = %q", value)
	if value == "" {
		return
	}
	for _, scheme := range []string{"http", "https"} {
		u := parseSystemProxy(value, scheme)
		if u == nil {
			t.Errorf("system proxy %q does not parse for scheme %s", value, scheme)
		}
	}
}
