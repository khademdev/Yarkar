// Package i18n holds the embedded message catalogs (fa default, en secondary)
// and Persian input normalization helpers. Logic code never hard-codes
// user-facing text; it asks a Catalog for a key.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
)

//go:embed catalogs/*.json
var catalogFS embed.FS

// Lang is a supported UI and reply language.
type Lang string

// Supported languages. Persian is the default.
const (
	LangFA Lang = "fa"
	LangEN Lang = "en"
)

// ParseLang maps a language tag to a supported Lang. Empty or unknown values
// fall back to Persian.
func ParseLang(s string) Lang {
	if s == "en" {
		return LangEN
	}
	return LangFA
}

// Catalog is a loaded message catalog for one language.
type Catalog struct {
	lang     Lang
	messages map[string]string
	fallback map[string]string
}

// New returns the catalog for lang. Unknown languages use Persian. The
// embedded catalogs are always present; if a manifest were somehow invalid
// the catalog degrades to returning keys instead of panicking.
func New(lang Lang) *Catalog {
	selected := ParseLang(string(lang))
	other := LangEN
	if selected == LangEN {
		other = LangFA
	}
	return &Catalog{
		lang:     selected,
		messages: loadCatalog(selected),
		fallback: loadCatalog(other),
	}
}

func loadCatalog(lang Lang) map[string]string {
	data, err := catalogFS.ReadFile("catalogs/" + string(lang) + ".json")
	if err != nil {
		return map[string]string{}
	}
	var msgs map[string]string
	if err := json.Unmarshal(data, &msgs); err != nil {
		return map[string]string{}
	}
	return msgs
}

// Lang returns the catalog language.
func (c *Catalog) Lang() Lang { return c.lang }

// T returns the message for key. A key missing from the selected language
// falls back to the other language, then to the key itself. It never panics.
func (c *Catalog) T(key string) string {
	if msg, ok := c.messages[key]; ok {
		return msg
	}
	if msg, ok := c.fallback[key]; ok {
		return msg
	}
	return key
}

// Tf returns T(key) formatted with fmt.Sprintf arguments.
func (c *Catalog) Tf(key string, args ...any) string {
	return fmt.Sprintf(c.T(key), args...)
}
