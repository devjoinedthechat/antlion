package token

import (
	"regexp"
	"strings"
	"testing"
)

func TestNewIsValidAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		tok, err := New()
		if err != nil {
			t.Fatal(err)
		}
		if !Valid(tok) {
			t.Fatalf("New returned an invalid token %q", tok)
		}
		if seen[tok] {
			t.Fatalf("duplicate token %q", tok)
		}
		seen[tok] = true
	}
}

func TestValid(t *testing.T) {
	tok, _ := New()
	cases := map[string]bool{
		tok:                          true,
		"":                           false,
		tok[:25]:                     false,
		tok + "a":                    false,
		"ABCDEFGHIJKLMNOPQRSTUVWXYZ": false, // uppercase must be normalised first
		"abcdefghijklmnopqrstuvwx01": false, // 0 and 1 are not base32
		"abcdefghijklmnopqrstuvwx-z": false,
	}
	for in, want := range cases {
		if got := Valid(in); got != want {
			t.Errorf("Valid(%q) = %v, want %v", in, got, want)
		}
	}
}

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestEveryWrittenFormParsesBackToTheSameToken(t *testing.T) {
	for i := 0; i < 200; i++ {
		tok, _ := New()
		u := UUID(tok)
		if !uuidV4.MatchString(u) {
			t.Fatalf("UUID(%q) = %q is not a well-formed version 4 UUID, so it would stand out", tok, u)
		}
		for _, form := range []string{tok, strings.ToUpper(tok), u, strings.ToUpper(u), Hex(tok), strings.ToUpper(Hex(tok))} {
			got, ok := Parse(form)
			if !ok || got != tok {
				t.Fatalf("Parse(%q) = %q, %v; want %q", form, got, ok, tok)
			}
		}
	}
}

func TestParseRejectsWhatIsNotAToken(t *testing.T) {
	tok, _ := New()
	u := UUID(tok)
	for _, s := range []string{"", "invoices", tok[:25], u[:35], strings.Replace(u, "-", "_", 1), strings.Repeat("g", 32), strings.Repeat("z", 36), u + "0"} {
		if got, ok := Parse(s); ok {
			t.Errorf("Parse(%q) accepted it as %q", s, got)
		}
	}
}

func TestFromHost(t *testing.T) {
	tok, _ := New()
	cases := map[string]string{
		tok + ".t.example.com":                  tok,
		"files." + tok + ".t.example.com.":      tok,
		strings.ToUpper(tok) + ".T.Example.COM": tok,
		Hex(tok) + ".t.example.com":             tok,
		"www.example.com":                       "",
		"":                                      "",
	}
	for in, want := range cases {
		if got := FromHost(in); got != want {
			t.Errorf("FromHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFromPath(t *testing.T) {
	tok, _ := New()
	u := UUID(tok)
	cases := []struct{ path, rest string }{
		{"/t/" + tok, ""},
		{"/t/" + tok + "/v1/invoices", "v1/invoices"},
		{"/api/v2/tenants/" + u + "/export", "export"},
		{"/" + u, ""},
		{"/files/" + strings.ToUpper(u) + "/backup/2024/", "backup/2024/"},
		{"/a//" + Hex(tok) + "/", ""},
	}
	for _, c := range cases {
		got, rest, ok := FromPath(c.path)
		if !ok || got != tok || rest != c.rest {
			t.Errorf("FromPath(%q) = %q, %q, %v; want %q, %q", c.path, got, rest, ok, tok, c.rest)
		}
	}
	for _, path := range []string{"", "/", "/healthz", "/api/v1/users/42", "/t/short"} {
		if _, _, ok := FromPath(path); ok {
			t.Errorf("FromPath(%q) found a token", path)
		}
	}
}
