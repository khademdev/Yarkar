//go:build !windows

package provider

// platformSystemProxy returns "" on non-Windows systems. Proxy configuration
// there comes only from HTTP_PROXY/HTTPS_PROXY/NO_PROXY environment variables,
// as before.
func platformSystemProxy() string { return "" }
