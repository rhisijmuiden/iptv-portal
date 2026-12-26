package epg

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestAppendEscapedMatchesEncodingXML(t *testing.T) {
	for _, s := range []string{
		"", "plain", `a "b" & 'c' <d> e`, "tab\there\nnew\rline", "ctrl\x01\x1f", "Café • 日本語 🎬",
		"bad \xff utf8", "\xef\xbf\xbe non-char", "\xed\xa0\x80 surrogate", "end&",
	} {
		var want strings.Builder
		xml.EscapeText(&want, []byte(s))
		if got := string(appendEscaped(nil, s)); got != want.String() {
			t.Errorf("appendEscaped(%q) = %q, want %q", s, got, want.String())
		}
	}
}

func FuzzAppendEscaped(f *testing.F) {
	f.Add("a<b>&\"'\t\n\r\x00\xff€")
	f.Fuzz(func(t *testing.T, s string) {
		var want strings.Builder
		xml.EscapeText(&want, []byte(s))
		if got := string(appendEscaped(nil, s)); got != want.String() {
			t.Fatalf("appendEscaped(%q) = %q, want %q", s, got, want.String())
		}
	})
}
