package server

import (
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"time"
)

var idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// newID returns an opaque ID with the given prefix (run_, msg_, apr_).
// The random part is 128 bits, like session IDs. If the OS random source
// fails, a time-based fallback keeps the server running.
func newID(prefix string) string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%s%d", prefix, time.Now().UnixNano())
	}
	return prefix + idEncoding.EncodeToString(buf)
}
