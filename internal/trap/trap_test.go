package trap

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

const tok = "abcdefghijklmnopqrstuvwxyz"

var ep = Endpoints{BaseURL: "https://c.example.test", DNSZone: "t.example.test."}

func mk(kind domain.Kind, params map[string]string) domain.Trap {
	return domain.Trap{ID: "trp_1", Token: tok, Kind: kind, Name: "n", Params: params}
}

func TestEveryKindRendersWithItsToken(t *testing.T) {
	for _, k := range domain.Kinds {
		a, err := Render(mk(k, nil), ep)
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		if a.Summary == "" || len(a.Files) == 0 {
			t.Errorf("%s: empty artifact", k)
		}
		for _, f := range a.Files {
			if !strings.Contains(f.Content, tok) {
				t.Errorf("%s: %s does not carry the token, so it could never bite", k, f.Name)
			}
		}
	}
}

func TestRenderIsStable(t *testing.T) {
	a1, _ := Render(mk(domain.KindHoneyRecord, nil), ep)
	a2, _ := Render(mk(domain.KindHoneyRecord, nil), ep)
	if a1.Parts["key"] == "" || a1.Parts["key"] != a2.Parts["key"] {
		t.Fatalf("the fake key must be the same on every render: %q vs %q", a1.Parts["key"], a2.Parts["key"])
	}
	other := mk(domain.KindHoneyRecord, nil)
	other.Token = "zyxwvutsrqponmlkjihgfedcba"
	a3, _ := Render(other, ep)
	if a3.Parts["key"] == a1.Parts["key"] {
		t.Fatal("two traps rendered the same fake key")
	}
}

func TestHoneyToolFileIsLoadable(t *testing.T) {
	for _, name := range HoneyToolPresets() {
		a, err := Render(mk(domain.KindHoneyTool, map[string]string{"preset": name}), ep)
		if err != nil {
			t.Fatal(err)
		}
		var h HoneyTool
		if err := json.Unmarshal([]byte(a.Files[0].Content), &h); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if h.Format != HoneyToolFormat || h.Name != name || h.ReportURL != "https://c.example.test/t/"+tok {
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

func TestValidate(t *testing.T) {
	if err := Validate(mk("nope", nil), ep); err == nil {
		t.Error("unknown kind accepted")
	}
	if err := Validate(mk(domain.KindHoneyTool, map[string]string{"preset": "nope"}), ep); err == nil {
		t.Error("unknown preset accepted")
	}
	if err := Validate(mk(domain.KindDNS, nil), Endpoints{BaseURL: ep.BaseURL}); err == nil {
		t.Error("dns trap accepted without a DNS zone")
	}
	unnamed := mk(domain.KindMaze, nil)
	unnamed.Name = " "
	if err := Validate(unnamed, ep); err == nil {
		t.Error("blank name accepted")
	}
}

func TestHostDropsTheZoneDot(t *testing.T) {
	if got := Host(mk(domain.KindDNS, nil), ep); got != tok+".t.example.test" {
		t.Fatalf("Host = %q", got)
	}
}

func TestInstructionMarkdownStaysOneComment(t *testing.T) {
	a, _ := Render(mk(domain.KindInstruction, map[string]string{"style": "helpful"}), ep)
	md := strings.TrimSpace(a.Parts["markdown"])
	if strings.Count(md, ")") != 1 || !strings.HasSuffix(md, ")") {
		t.Fatalf("a stray parenthesis would end the markdown comment early: %q", md)
	}
}
