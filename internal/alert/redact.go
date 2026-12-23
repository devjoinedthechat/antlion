package alert

import (
	"strings"
	"unicode"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/token"
)

// Redacted is what an alert shows where the trap's own token was.
const Redacted = "[token]"

// redactor removes every written form of one trap's token from text. An
// alert may be forwarded widely, and whoever holds the token can find the
// trap, so the path, host name, query or body that carried it must not.
type redactor struct{ forms []string }

func newRedactor(tok string) redactor {
	canonical, ok := token.Parse(tok)
	if !ok {
		return redactor{}
	}
	// The canonical form is also the DNS label form. Matching ignores letter
	// case, so the upper-case forms a resolver or a client chose are caught.
	return redactor{forms: []string{token.UUID(canonical), token.Hex(canonical), canonical}}
}

func (r redactor) text(s string) string {
	for _, f := range r.forms {
		s = replaceFold(s, f, Redacted)
	}
	return s
}

// replaceFold replaces every match of form in s, ignoring ASCII letter case.
// Every form of a token is ASCII, so a byte-wise match is exact.
func replaceFold(s, form, with string) string {
	if form == "" || len(s) < len(form) {
		return s
	}
	var sb strings.Builder
	last := 0
	for i := 0; i+len(form) <= len(s); {
		if strings.EqualFold(s[i:i+len(form)], form) {
			sb.WriteString(s[last:i])
			sb.WriteString(with)
			i += len(form)
			last = i
			continue
		}
		i++
	}
	if last == 0 {
		return s
	}
	sb.WriteString(s[last:])
	return sb.String()
}

// value returns a copy of v with every string in it redacted, map keys too.
// It copies rather than edits: the stored bite keeps everything.
func (r redactor) value(v any) any {
	switch x := v.(type) {
	case string:
		return r.text(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[r.text(k)] = r.value(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = r.value(e)
		}
		return out
	default:
		return v
	}
}

func (r redactor) bite(b domain.Bite) domain.Bite {
	if len(r.forms) == 0 {
		return b
	}
	for _, s := range []*string{&b.SourceIP, &b.Client, &b.UserAgent, &b.Method, &b.Path, &b.DNSName, &b.DNSType, &b.Tool, &b.Session} {
		*s = r.text(*s)
	}
	if b.Detail != nil {
		b.Detail = r.value(b.Detail).(map[string]any)
	}
	return b
}

// oneLine turns every run of control characters, line breaks and text
// direction overrides into one space. Visitors choose much of what an alert
// says, and a newline or a direction override in it could make an alert
// read as two, or as something else.
func oneLine(s string) string {
	var sb strings.Builder
	gap := false
	for _, c := range s {
		if unicode.IsControl(c) || unicode.In(c, unicode.Zl, unicode.Zp) || (c >= '\u202a' && c <= '\u202e') || (c >= '\u2066' && c <= '\u2069') {
			if !gap {
				sb.WriteByte(' ')
			}
			gap = true
			continue
		}
		gap = false
		sb.WriteRune(c)
	}
	return sb.String()
}
