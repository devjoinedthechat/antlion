package main

import (
	"strings"
	"testing"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

func TestPrintableShowsControlCharactersAsCodes(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"GET /share/x", "GET /share/x"},
		{"naïve café ✓", "naïve café ✓"},
		{"a\x1b]52;c;ZXZpbA==\x07b", `a\u001b]52;c;ZXZpbA==\u0007b`},
		{"line one\nline two\r", `line one\u000aline two\u000d`},
		{"tab\there", `tab\u0009here`},
		{"right\u202eto-left", `right\u202eto-left`},
		{"del\x7f", `del\u007f`},
	} {
		if got := printable(tc.in); got != tc.want {
			t.Errorf("printable(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// What a visitor sent must reach the terminal as text. An escape sequence in
// a path or a session name is the visitor writing to the operator's screen.
func TestDescribeBiteNeverPrintsAControlCharacter(t *testing.T) {
	evil := "x\x1b[2J\x1b]52;c;ZXZpbA==\x07\ny"
	bites := []domain.Bite{
		{Channel: domain.ChannelTool, Tool: evil, Session: evil},
		{Channel: domain.ChannelDNS, DNSName: evil, DNSType: evil},
		{Channel: domain.ChannelLeak, Session: evil, Detail: map[string]any{"where": evil}},
		{Channel: domain.ChannelHTTP, Method: evil, Path: evil},
	}
	for _, b := range bites {
		out := describeBite(b)
		if strings.ContainsAny(out, "\x1b\x07\n\r") {
			t.Errorf("%s bite printed a control character: %q", b.Channel, out)
		}
	}
}
