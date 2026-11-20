package trap

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// A honey tool works best when it reads like the tools around it and worst
// when it is close enough to a real one that an agent doing its job might
// call it. Suggest handles both: it names each preset the way the agent's
// own tools are named, and warns about the ones that sit too near a real tool.

// Suggestion is a honey tool proposed for one agent.
type Suggestion struct {
	Preset string `json:"preset"`
	// Name is the tool name to use, in the style of the agent's own tools.
	Name string `json:"name"`
	// Near is a real tool this one could be confused with, or "".
	Near string `json:"near,omitempty"`
}

// ParseToolNames reads the names of an agent's tools from any of the shapes
// they are usually kept in: an OpenAI or Anthropic tool array, an MCP
// tools/list result, a JSON array of strings, or one name per line.
func ParseToolNames(data []byte) ([]string, error) {
	var names []string
	add := func(n string) {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	type entry struct {
		Name     string `json:"name"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	fromEntries := func(list []json.RawMessage) {
		for _, raw := range list {
			var s string
			if json.Unmarshal(raw, &s) == nil {
				add(s)
				continue
			}
			var e entry
			if json.Unmarshal(raw, &e) == nil {
				if e.Function.Name != "" {
					add(e.Function.Name)
				} else {
					add(e.Name)
				}
			}
		}
	}
	trimmed := strings.TrimSpace(string(data))
	switch {
	case strings.HasPrefix(trimmed, "["):
		var list []json.RawMessage
		if err := json.Unmarshal(data, &list); err != nil {
			return nil, fmt.Errorf("tool list is not valid JSON: %w", err)
		}
		fromEntries(list)
	case strings.HasPrefix(trimmed, "{"):
		var wrap struct {
			Tools  []json.RawMessage `json:"tools"`
			Result struct {
				Tools []json.RawMessage `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(data, &wrap); err != nil {
			return nil, fmt.Errorf("tool list is not valid JSON: %w", err)
		}
		fromEntries(wrap.Tools)
		fromEntries(wrap.Result.Tools)
	default:
		for _, line := range strings.Split(trimmed, "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
				add(line)
			}
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("found no tool names")
	}
	return names, nil
}

var camelBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// words splits a tool name into lowercase words, whatever its style.
func words(name string) []string {
	spaced := camelBoundary.ReplaceAllString(name, "$1 $2")
	return strings.FieldsFunc(strings.ToLower(spaced), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// styleOf names the way one tool name joins its words.
func styleOf(name string) string {
	switch {
	case strings.Contains(name, "."):
		return "dot"
	case strings.Contains(name, "_"):
		return "snake"
	case strings.Contains(name, "-"):
		return "kebab"
	case camelBoundary.MatchString(name):
		return "camel"
	}
	return ""
}

func join(style string, w []string) string {
	if len(w) == 0 {
		return ""
	}
	if style == "pascal" {
		out := ""
		for _, x := range w {
			out += strings.ToUpper(x[:1]) + x[1:]
		}
		return out
	}
	return namers[style](w)
}

// near reports whether two word lists describe much the same action: the
// same verb and at least half of the remaining words in common.
func near(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 || a[0] != b[0] {
		return false
	}
	in := map[string]bool{}
	for _, w := range b[1:] {
		in[strings.TrimSuffix(w, "s")] = true
	}
	shared, rest := 0, 0
	for _, w := range a[1:] {
		if w == "all" {
			continue
		}
		rest++
		if in[strings.TrimSuffix(w, "s")] {
			shared++
		}
	}
	return rest > 0 && shared*2 >= rest
}

// Suggest proposes a honey tool for each preset, named like the given real
// tools. Presets that sit near a real tool come last, flagged.
func Suggest(real []string) []Suggestion {
	// The style most of the real tools use.
	votes := map[string]int{}
	pascal := 0
	for _, n := range real {
		if s := styleOf(n); s != "" {
			votes[s]++
		}
		if n != "" && unicode.IsUpper(rune(n[0])) && !strings.ContainsAny(n, "._-") {
			pascal++
		}
	}
	style, top := "snake", 0
	for _, s := range []string{"snake", "camel", "kebab", "dot"} {
		if votes[s] > top {
			style, top = s, votes[s]
		}
	}
	if pascal*2 > len(real) {
		style = "pascal"
	}

	// A namespace most of the real tools share, such as "crm" in
	// crm_get_account. With dots it is a true namespace: crm.getAccount.
	first := map[string]int{}
	for _, n := range real {
		if w := words(n); len(w) > 1 {
			first[w[0]]++
		}
	}
	prefix := ""
	for w, c := range first {
		if c*5 >= len(real)*3 && len(real) >= 3 {
			prefix = w
		}
	}
	inner := style
	if style == "dot" && prefix != "" {
		// What follows the namespace has a style of its own.
		innerVotes := map[string]int{}
		for _, n := range real {
			if _, after, ok := strings.Cut(n, "."); ok {
				if s := styleOf(after); s != "" && s != "dot" {
					innerVotes[s]++
				}
			}
		}
		inner, top = "camel", 0
		for _, s := range []string{"camel", "snake", "kebab"} {
			if innerVotes[s] > top {
				inner, top = s, innerVotes[s]
			}
		}
	}

	taken := map[string]bool{}
	realWords := make([][]string, len(real))
	for i, n := range real {
		taken[strings.ToLower(n)] = true
		realWords[i] = words(n)
		if prefix != "" && len(realWords[i]) > 1 && realWords[i][0] == prefix {
			realWords[i] = realWords[i][1:]
		}
	}

	var out []Suggestion
	for _, preset := range HoneyToolPresets() {
		w := strings.Split(preset, "_")
		var name string
		switch {
		case prefix != "" && style == "dot":
			name = prefix + "." + join(inner, w)
		case prefix != "":
			name = join(style, append([]string{prefix}, w...))
		default:
			name = join(style, w)
		}
		s := Suggestion{Preset: preset, Name: name}
		for i, rw := range realWords {
			if near(w, rw) {
				s.Near = real[i]
				break
			}
		}
		if taken[strings.ToLower(name)] {
			s.Near = name // the agent already has a tool of exactly this name
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(a, b int) bool { return (out[a].Near == "") && (out[b].Near != "") })
	return out
}
