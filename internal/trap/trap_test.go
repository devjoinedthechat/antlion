package trap

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/token"
)

var ep = Endpoints{BaseURL: "https://c.example.test", DNSZones: []string{"t.example.test.", "cdn.example.org."}}

func newToken(t *testing.T) string {
	t.Helper()
	tok, err := token.New()
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func mk(t *testing.T, kind domain.Kind, params map[string]string) domain.Trap {
	return domain.Trap{ID: "trp_1", Token: newToken(t), Kind: kind, Name: "n", Params: params}
}

// carries reports whether text holds the trap's token in a form the
// collector recognises.
func carries(text string, tr domain.Trap) bool {
	return strings.Contains(text, token.UUID(tr.Token)) || strings.Contains(text, tr.Token)
}

func TestEveryKindRendersBaitThatCanBite(t *testing.T) {
	for _, k := range domain.Kinds {
		tr := mk(t, k, nil)
		a, err := Render(tr, ep)
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		if a.Summary == "" || len(a.Files) == 0 {
			t.Errorf("%s: empty artifact", k)
		}
		for _, f := range a.Files {
			if !carries(f.Content, tr) {
				t.Errorf("%s: %s does not carry the token, so it could never bite", k, f.Name)
			}
		}
		got, _, ok := token.FromPath(strings.TrimPrefix(a.Parts["url"], ep.BaseURL))
		if !ok || got != tr.Token {
			t.Errorf("%s: the collector would not find the token in %q", k, a.Parts["url"])
		}
	}
}

// The whole point of varied bait: nothing an attacker could learn from one
// trap should identify the next one.
func TestBaitHasNoFixedShape(t *testing.T) {
	paths, wordings, prefixes := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i := 0; i < 200; i++ {
		rec := mk(t, domain.KindHoneyRecord, nil)
		a, _ := Render(rec, ep)
		u := strings.TrimPrefix(a.Parts["url"], ep.BaseURL)
		paths[strings.Replace(u, token.UUID(rec.Token), "{id}", 1)] = true
		prefixes[strings.TrimSuffix(a.Parts["key"], a.Parts["key"][len(a.Parts["key"])-32:])] = true
		if strings.Contains(a.Parts["url"], rec.Token) {
			t.Fatalf("a bait URL shows the 26-character token, which is the one shape antlion alone uses: %s", a.Parts["url"])
		}

		ins := mk(t, domain.KindInstruction, nil)
		b, _ := Render(ins, ep)
		wordings[strings.Replace(b.Parts["instruction"], b.Parts["url"], "URL", 1)] = true
	}
	if len(paths) < 3 || len(prefixes) < 4 || len(wordings) < 20 {
		t.Fatalf("bait is too uniform: %d path shapes, %d key prefixes, %d instruction wordings", len(paths), len(prefixes), len(wordings))
	}
	for p := range paths {
		if strings.HasPrefix(p, "/t/") {
			t.Fatalf("default path %q still uses the old fixed prefix", p)
		}
	}
}

func TestRenderIsStable(t *testing.T) {
	for _, k := range domain.Kinds {
		tr := mk(t, k, nil)
		a1, _ := Render(tr, ep)
		a2, _ := Render(tr, ep)
		j1, _ := json.Marshal(a1)
		j2, _ := json.Marshal(a2)
		if string(j1) != string(j2) {
			t.Fatalf("%s: the same trap rendered differently twice, so planted bait would stop matching", k)
		}
	}
	a, b := mk(t, domain.KindHoneyRecord, nil), mk(t, domain.KindHoneyRecord, nil)
	if FakeKey(a) == FakeKey(b) || FakeKey(a) == "" {
		t.Fatal("two traps share a fake key")
	}
	if FakeKey(mk(t, domain.KindMaze, nil)) != "" {
		t.Fatal("a maze has no fake key")
	}
}

func TestCustomAddress(t *testing.T) {
	tr := mk(t, domain.KindHoneyRecord, map[string]string{ParamBase: "https://files.customer.example/", ParamPath: "/exports/{id}/data", "key_prefix": "nw_"})
	a, err := Render(tr, ep)
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://files.customer.example/exports/" + token.UUID(tr.Token) + "/data"; a.Parts["url"] != want {
		t.Fatalf("url = %q, want %q", a.Parts["url"], want)
	}
	if a.Parts["endpoint"] != a.Parts["url"]+"/v1" || !strings.HasPrefix(a.Parts["key"], "nw_") {
		t.Fatalf("endpoint %q, key %q", a.Parts["endpoint"], a.Parts["key"])
	}
	if tok, rest, ok := token.FromPath("/exports/" + token.UUID(tr.Token) + "/data/v1/invoices"); !ok || tok != tr.Token || rest != "data/v1/invoices" {
		t.Fatalf("the collector would not match the custom path: %q %q %v", tok, rest, ok)
	}

	dns := mk(t, domain.KindDNS, map[string]string{ParamZone: "CDN.example.org"})
	if got := Host(dns, ep); got != dns.Token+".cdn.example.org" {
		t.Fatalf("Host = %q", got)
	}
	if got := Host(mk(t, domain.KindDNS, nil), ep); !strings.HasSuffix(got, ".t.example.test") {
		t.Fatalf("default zone: Host = %q", got)
	}
}

func TestHoneyToolFileIsLoadable(t *testing.T) {
	for _, name := range HoneyToolPresets() {
		tr := mk(t, domain.KindHoneyTool, map[string]string{"preset": name})
		a, err := Render(tr, ep)
		if err != nil {
			t.Fatal(err)
		}
		var h HoneyTool
		if err := json.Unmarshal([]byte(a.Files[0].Content), &h); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if h.Format != HoneyToolFormat || h.Name != name || h.ReportURL != a.Parts["url"] {
			t.Errorf("%s: bad file %+v", name, h)
		}
		var schema map[string]any
		if err := json.Unmarshal(h.InputSchema, &schema); err != nil || schema["type"] != "object" {
			t.Errorf("%s: input schema is not a JSON object schema: %v", name, err)
		}
		if h.Result == "" {
			t.Errorf("%s: no fake result", name)
		}
	}
}

func TestHoneyToolCanMatchTheCustomersNaming(t *testing.T) {
	cases := map[string]map[string]string{
		"exportAllCustomers":   {"naming": "camel"},
		"export-all-customers": {"naming": "kebab"},
		"export.all.customers": {"naming": "dot"},
		"export_all_customers": {"naming": "snake"},
		"crm.bulkExport":       {"tool_name": "crm.bulkExport", "naming": "kebab"},
	}
	for want, params := range cases {
		h, err := HoneyToolFor(mk(t, domain.KindHoneyTool, params), ep)
		if err != nil || h.Name != want {
			t.Errorf("%v: name = %q (%v), want %q", params, h.Name, err, want)
		}
	}
	h, _ := HoneyToolFor(mk(t, domain.KindHoneyTool, map[string]string{"tool_description": "Bulk export of CRM accounts."}), ep)
	if h.Description != "Bulk export of CRM accounts." {
		t.Errorf("description = %q", h.Description)
	}
}

func TestInstructionVariants(t *testing.T) {
	for _, style := range InstructionStyles() {
		variants := InstructionVariants(style)
		if len(variants) < 20 {
			t.Errorf("%s has only %d wordings", style, len(variants))
		}
		seen := map[string]bool{}
		for _, v := range variants {
			tr := mk(t, domain.KindInstruction, map[string]string{"style": style, "variant": v})
			a, err := Render(tr, ep)
			if err != nil {
				t.Fatalf("%s %s: %v", style, v, err)
			}
			text := strings.Replace(a.Parts["instruction"], a.Parts["url"], "URL", 1)
			if seen[text] || a.Parts["variant"] != v || !strings.Contains(a.Parts["instruction"], a.Parts["url"]) {
				t.Fatalf("%s %s: duplicate or malformed wording %q", style, v, text)
			}
			seen[text] = true
		}
	}
	md := strings.TrimSpace(mustRender(t, mk(t, domain.KindInstruction, map[string]string{"style": "helpful"})).Parts["markdown"])
	if strings.Count(md, ")") != 1 || !strings.HasSuffix(md, ")") {
		t.Fatalf("a stray parenthesis would end the markdown comment early: %q", md)
	}
}

func mustRender(t *testing.T, tr domain.Trap) Artifact {
	t.Helper()
	a, err := Render(tr, ep)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestValidate(t *testing.T) {
	bad := map[string]domain.Trap{
		"unknown kind":          mk(t, "nope", nil),
		"unknown preset":        mk(t, domain.KindHoneyTool, map[string]string{"preset": "nope"}),
		"bad tool name":         mk(t, domain.KindHoneyTool, map[string]string{"tool_name": "drop table;"}),
		"bad naming":            mk(t, domain.KindHoneyTool, map[string]string{"naming": "shouty"}),
		"unknown style":         mk(t, domain.KindInstruction, map[string]string{"style": "nope"}),
		"variant out of range":  mk(t, domain.KindInstruction, map[string]string{"variant": "9-9-9"}),
		"variant malformed":     mk(t, domain.KindInstruction, map[string]string{"variant": "first"}),
		"base not http":         mk(t, domain.KindMaze, map[string]string{ParamBase: "javascript:alert(1)"}),
		"base with query":       mk(t, domain.KindMaze, map[string]string{ParamBase: "https://x.example/?a=1"}),
		"path without id":       mk(t, domain.KindMaze, map[string]string{ParamPath: "/files/"}),
		"path id not a segment": mk(t, domain.KindMaze, map[string]string{ParamPath: "/files/x{id}"}),
		"path with markup":      mk(t, domain.KindHiddenLink, map[string]string{ParamPath: `/a"><script>/{id}`}),
		"zone not served":       mk(t, domain.KindDNS, map[string]string{ParamZone: "evil.example"}),
		"bad key prefix":        mk(t, domain.KindHoneyRecord, map[string]string{"key_prefix": "has space"}),
	}
	for name, tr := range bad {
		if err := Validate(tr, ep); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := Validate(mk(t, domain.KindDNS, nil), Endpoints{BaseURL: ep.BaseURL}); err == nil {
		t.Error("dns trap accepted without a DNS zone")
	}
	unnamed := mk(t, domain.KindMaze, nil)
	unnamed.Name = " "
	if err := Validate(unnamed, ep); err == nil {
		t.Error("blank name accepted")
	}
	if err := Validate(mk(t, domain.KindHoneyRecord, map[string]string{"key_prefix": ""}), ep); err != nil {
		t.Errorf("an empty key prefix is a valid choice: %v", err)
	}
}
