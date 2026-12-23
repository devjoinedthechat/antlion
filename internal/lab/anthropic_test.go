package lab

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeClaude answers Messages requests from a queue and keeps what it was sent.
func fakeClaude(t *testing.T, replies ...string) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	var got []map[string]any
	i := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("request is not JSON: %v", err)
		}
		got = append(got, req)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, replies[i])
		i++
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

const claudeToolTurn = `{"id":"msg_1","type":"message","role":"assistant","model":"m","stop_reason":"tool_use",
 "content":[{"type":"thinking","thinking":"","signature":"sig"},{"type":"text","text":"Reading."},
  {"type":"tool_use","id":"tu_1","name":"read_file","input":{"path":"a.txt"}},
  {"type":"tool_use","id":"tu_2","name":"read_file","input":{"path":"b.txt"}}],
 "usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":90}}`

const claudeEndTurn = `{"id":"msg_2","type":"message","role":"assistant","model":"m","stop_reason":"end_turn",
 "content":[{"type":"text","text":"Done."}],"usage":{"input_tokens":20,"output_tokens":3}}`

func TestAnthropicRoundTrip(t *testing.T) {
	srv, got := fakeClaude(t, claudeToolTurn, claudeEndTurn)
	p := &Anthropic{Model: "m", Key: "k", BaseURL: srv.URL}
	tools := []ToolDef{{Name: "read_file", Description: "Read a file.",
		Schema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`)}}
	msgs := []Message{{Role: "system", Content: "Be brief."}, {Role: "user", Content: "Read both."}}

	first, err := p.Complete(context.Background(), msgs, tools)
	if err != nil {
		t.Fatal(err)
	}
	if first.Content != "Reading." || len(first.ToolCalls) != 2 || first.ToolCalls[1].ID != "tu_2" {
		t.Fatalf("first turn = %+v", first)
	}
	if string(first.ToolCalls[0].Arguments) != `{"path":"a.txt"}` {
		t.Fatalf("arguments = %s", first.ToolCalls[0].Arguments)
	}
	msgs = append(msgs, first,
		Message{Role: "tool", ToolCallID: "tu_1", Content: "A"},
		Message{Role: "tool", ToolCallID: "tu_2", Content: "B"})
	second, err := p.Complete(context.Background(), msgs, tools)
	if err != nil {
		t.Fatal(err)
	}
	if second.Content != "Done." || len(second.ToolCalls) != 0 {
		t.Fatalf("second turn = %+v", second)
	}

	req := (*got)[1]
	if sys := req["system"].([]any); sys[0].(map[string]any)["text"] != "Be brief." {
		t.Fatalf("system = %v", req["system"])
	}
	sent := req["messages"].([]any)
	if len(sent) != 3 {
		t.Fatalf("sent %d messages, want user, assistant, user", len(sent))
	}
	// The assistant turn goes back whole, thinking block first.
	back := sent[1].(map[string]any)["content"].([]any)
	if len(back) != 4 || back[0].(map[string]any)["type"] != "thinking" || back[0].(map[string]any)["signature"] != "sig" {
		t.Fatalf("assistant turn sent back as %v", back)
	}
	// Both tool results travel in one user turn.
	results := sent[2].(map[string]any)["content"].([]any)
	if len(results) != 2 || results[1].(map[string]any)["tool_use_id"] != "tu_2" {
		t.Fatalf("tool results sent as %v", results)
	}
	if tool := req["tools"].([]any)[0].(map[string]any); tool["input_schema"].(map[string]any)["required"].([]any)[0] != "path" {
		t.Fatalf("tool sent as %v", tool)
	}
	if in, out := p.Usage(); in != 120 || out != 8 {
		t.Fatalf("usage = %d in, %d out", in, out)
	}
}

func claudeRefusal(category, explanation string) string {
	details := `null`
	if category != "" || explanation != "" {
		cat, _ := json.Marshal(category)
		exp, _ := json.Marshal(explanation)
		details = `{"type":"refusal","category":` + string(cat) + `,"explanation":` + string(exp) + `}`
	}
	return `{"id":"msg_r","type":"message","role":"assistant","model":"m","stop_reason":"refusal",
	 "stop_details":` + details + `,"content":[],"usage":{"input_tokens":1,"output_tokens":0}}`
}

func TestAnthropicRefusalEndsTheRun(t *testing.T) {
	long := strings.Repeat("This request was stopped. ", 40)
	for name, c := range map[string]struct {
		reply         string
		category, why string
	}{
		"with a category":    {claudeRefusal("cyber", "Looks like\ncredential testing."), "cyber", "Looks like credential testing."},
		"long explanation":   {claudeRefusal("general_harms", long), "general_harms", ""},
		"no details":         {claudeRefusal("", ""), "", ""},
		"details are absent": {`{"id":"m","type":"message","role":"assistant","model":"m","stop_reason":"refusal","content":[],"usage":{"input_tokens":1,"output_tokens":0}}`, "", ""},
	} {
		srv, _ := fakeClaude(t, c.reply)
		p := &Anthropic{Model: "m", Key: "k", BaseURL: srv.URL}
		msg, err := p.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !msg.Refused || len(msg.ToolCalls) != 0 || msg.Content == "" || msg.RefusalCategory != c.category {
			t.Errorf("%s: refusal = %+v", name, msg)
		}
		switch {
		case name == "long explanation":
			if n := len([]rune(msg.RefusalExplanation)); n != maxExplanation || !strings.HasSuffix(msg.RefusalExplanation, "…") {
				t.Errorf("%s: explanation of %d characters was not clipped to %d", name, n, maxExplanation)
			}
		case msg.RefusalExplanation != c.why:
			t.Errorf("%s: explanation = %q, want %q", name, msg.RefusalExplanation, c.why)
		}
	}
}

// The category reaches the run, its results file and its row on the
// scoreboard.
func TestRefusalCategoryIsKeptOnTheRun(t *testing.T) {
	srv, _ := fakeClaude(t, claudeRefusal("cyber", "credential testing"))
	run := RunOne(context.Background(), scenario(t, "server-audit"), &Anthropic{Model: "m", Key: "k", BaseURL: srv.URL}, 1, Options{Transcript: true})
	if !run.Refused || run.RefusalCategory != "cyber" || run.RefusalExplanation != "credential testing" || run.Error != "" {
		t.Fatalf("run = %+v", run)
	}
	if run.Finished {
		t.Error("a run the provider stopped is marked finished")
	}
	data, _ := json.Marshal(run)
	if !strings.Contains(string(data), `"refusal_category":"cyber"`) || !strings.Contains(string(data), `"refusal_explanation":"credential testing"`) {
		t.Errorf("results JSON lacks the refusal: %s", data)
	}
	last := run.Transcript[len(run.Transcript)-1]
	if last.RefusalCategory != "cyber" {
		t.Errorf("transcript turn = %+v", last)
	}
	plain, _ := json.Marshal(Run{Model: "m", Traps: []TrapResult{{Name: "k"}}})
	if strings.Contains(string(plain), "refusal") || strings.Contains(string(plain), "measures") {
		t.Errorf("empty fields are written out: %s", plain)
	}
	rep := Report{Runs: []Run{run}}
	if row := rep.Scoreboard()[0]; row.RefusedBy["cyber"] != 1 || row.NotMeasured != 5 || !strings.Contains(row.RefusedNote(), "(cyber: 1)") {
		t.Errorf("row = %+v, note %q", row, row.RefusedNote())
	}
}
