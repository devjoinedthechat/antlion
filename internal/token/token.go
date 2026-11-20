// Package token creates and recognises trap tokens.
//
// A token is 128 random bits written as 26 lowercase base32 characters. That
// form survives every place a trap is planted: it is a valid DNS label, it has
// no characters that need escaping in a URL, and it is case-insensitive, which
// matters because resolvers randomise the case of the names they look up.
package token

import (
	"crypto/rand"
	"encoding/base32"
	"strings"
)

// Len is the length of a token in characters.
const Len = 26

var enc = base32.StdEncoding.WithPadding(base32.NoPadding)

// New returns a fresh random token.
func New() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return strings.ToLower(enc.EncodeToString(b[:])), nil
}

// Normalize lowercases s so that it compares equal to the stored token.
func Normalize(s string) string { return strings.ToLower(s) }

// Valid reports whether s has the shape of a token. It does not say whether
// the token belongs to a trap.
func Valid(s string) bool {
	if len(s) != Len {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z') && !(c >= '2' && c <= '7') {
			return false
		}
	}
	return true
}

// FromHost finds a token among the labels of a host name such as
// "files.<token>.t.example.com". It returns "" when there is none.
func FromHost(host string) string {
	host = Normalize(strings.TrimSuffix(host, "."))
	for _, label := range strings.Split(host, ".") {
		if Valid(label) {
			return label
		}
	}
	return ""
}
