package token

import "testing"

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

func TestFromHost(t *testing.T) {
	tok, _ := New()
	mixed := []byte(tok)
	for i := range mixed {
		if i%2 == 0 && mixed[i] >= 'a' {
			mixed[i] -= 32
		}
	}
	cases := map[string]string{
		tok + ".t.example.com":             tok,
		"files." + tok + ".t.example.com.": tok,
		string(mixed) + ".T.Example.COM":   tok,
		"www.example.com":                  "",
		"":                                 "",
	}
	for in, want := range cases {
		if got := FromHost(in); got != want {
			t.Errorf("FromHost(%q) = %q, want %q", in, got, want)
		}
	}
}
