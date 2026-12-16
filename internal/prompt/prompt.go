// Package prompt holds the embedded English system prompt for the agent.
package prompt

import (
	_ "embed"
	"strings"
)

//go:embed system.md
var systemMD string

// System returns the system prompt sent at the start of every model request.
// It is English by design; it instructs the model to reply in Persian unless
// the user writes in another language.
func System() string {
	return strings.TrimSpace(systemMD) + "\n"
}
