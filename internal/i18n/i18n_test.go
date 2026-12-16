package i18n

import (
	"strings"
	"testing"
)

func TestCatalogsHaveSameKeys(t *testing.T) {
	fa := loadCatalog(LangFA)
	en := loadCatalog(LangEN)
	if len(fa) == 0 || len(en) == 0 {
		t.Fatalf("catalogs are empty: fa=%d en=%d", len(fa), len(en))
	}
	for key, val := range fa {
		if strings.TrimSpace(val) == "" {
			t.Errorf("fa[%q] is empty", key)
		}
		if other, ok := en[key]; !ok {
			t.Errorf("en catalog is missing key %q", key)
		} else if strings.TrimSpace(other) == "" {
			t.Errorf("en[%q] is empty", key)
		}
	}
	for key := range en {
		if _, ok := fa[key]; !ok {
			t.Errorf("fa catalog is missing key %q", key)
		}
	}
}

func TestTLookupAndFallback(t *testing.T) {
	fa := New(LangFA)
	en := New(LangEN)
	if fa.Lang() != LangFA || en.Lang() != LangEN {
		t.Fatalf("langs: fa=%q en=%q", fa.Lang(), en.Lang())
	}
	if fa.T("cli.cancelled") != "لغو شد." {
		t.Errorf("fa cli.cancelled = %q", fa.T("cli.cancelled"))
	}
	if en.T("cli.cancelled") != "Cancelled." {
		t.Errorf("en cli.cancelled = %q", en.T("cli.cancelled"))
	}
	if fa.T("no.such.key") != "no.such.key" {
		t.Errorf("missing key = %q, want key itself", fa.T("no.such.key"))
	}

	partial := &Catalog{
		lang:     LangFA,
		messages: map[string]string{"a": "فارسی"},
		fallback: map[string]string{"b": "fallback"},
	}
	if partial.T("a") != "فارسی" || partial.T("b") != "fallback" || partial.T("c") != "c" {
		t.Errorf("partial fallback failed: %q %q %q", partial.T("a"), partial.T("b"), partial.T("c"))
	}
}

func TestUnknownLangFallsBackToPersian(t *testing.T) {
	for _, in := range []string{"", "de", "FA", "persian"} {
		if got := ParseLang(in); got != LangFA {
			t.Errorf("ParseLang(%q) = %q, want fa", in, got)
		}
		c := New(Lang(in))
		if c.Lang() != LangFA {
			t.Errorf("New(%q).Lang() = %q, want fa", in, c.Lang())
		}
	}
	if ParseLang("en") != LangEN {
		t.Error("ParseLang(en) != en")
	}
}

func TestTf(t *testing.T) {
	c := New(LangEN)
	if got := c.Tf("cli.error", "boom"); got != "Error: boom" {
		t.Errorf("Tf = %q", got)
	}
}
