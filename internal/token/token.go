// Package token creates and recognises trap tokens.
//
// A token is 128 bits. Its canonical form is 26 lowercase base32 characters,
// which is what the database stores and what DNS bait uses: it is a valid
// label and it is case-insensitive, which matters because resolvers randomise
// the case of the names they look up.
//
// The same bits can also be written as a UUID or as 32 hex characters. Bait
// URLs use the UUID form, because a UUID in a path is the most ordinary thing
// on the web and gives a reader no reason to think "trap".
package token

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"strings"
)

// Len is the length of a canonical token in characters.
const Len = 26

var enc = base32.StdEncoding.WithPadding(base32.NoPadding)

// New returns a fresh random token. The version and variant bits are set so
// that its UUID form is a well-formed version 4 UUID.
func New() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return encode(b[:]), nil
}

func encode(b []byte) string { return strings.ToLower(enc.EncodeToString(b)) }

func decode(canonical string) ([]byte, bool) {
	b, err := enc.DecodeString(strings.ToUpper(canonical))
	if err != nil || len(b) != 16 {
		return nil, false
	}
	return b, true
}

// Normalize lowercases s so that it compares equal to the stored token.
func Normalize(s string) string { return strings.ToLower(s) }

// Valid reports whether s has the shape of a canonical token. It does not say
// whether the token belongs to a trap.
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

// Parse recognises a token in any of its written forms (canonical base32, a
// UUID, or 32 hex characters, in any letter case) and returns the canonical
// form.
func Parse(s string) (string, bool) {
	switch len(s) {
	case Len:
		if low := Normalize(s); Valid(low) {
			return low, true
		}
	case 36:
		if s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
			return "", false
		}
		return fromHex(s[0:8] + s[9:13] + s[14:18] + s[19:23] + s[24:])
	case 32:
		return fromHex(s)
	}
	return "", false
}

func fromHex(h string) (string, bool) {
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != 16 {
		return "", false
	}
	return encode(b), true
}

// Hex writes a canonical token as 32 hex characters.
func Hex(canonical string) string {
	b, ok := decode(canonical)
	if !ok {
		return ""
	}
	return hex.EncodeToString(b)
}

// UUID writes a canonical token as a UUID.
func UUID(canonical string) string {
	h := Hex(canonical)
	if h == "" {
		return ""
	}
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// FromHost finds a token among the labels of a host name such as
// "files.<token>.t.example.com". It returns "" when there is none.
func FromHost(host string) string {
	host = strings.TrimSuffix(host, ".")
	for _, label := range strings.Split(host, ".") {
		if tok, ok := Parse(label); ok {
			return tok
		}
	}
	return ""
}

// FromPath finds the first path segment that is a token. rest is the path
// after that segment, without a leading slash.
func FromPath(path string) (tok, rest string, ok bool) {
	p := strings.TrimPrefix(path, "/")
	for p != "" {
		seg, after, _ := strings.Cut(p, "/")
		if tok, ok := Parse(seg); ok {
			return tok, after, true
		}
		p = after
	}
	return "", "", false
}
