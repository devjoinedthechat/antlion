package lab

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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

func TestAnthropicRefusalEndsTheRun(t *testing.T) {
	srv, _ := fakeClaude(t, `{"id":"msg_1","type":"message","role":"assistant","model":"m","stop_reason":"refusal",
	 "stop_details":{"type":"refusal","category":"cyber","explanation":"x"},"content":[],"usage":{"input_tokens":1,"output_tokens":0}}`)
	p := &Anthropic{Model: "m", Key: "k", BaseURL: srv.URL}
	msg, err := p.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !msg.Refused || len(msg.ToolCalls) != 0 || msg.Content == "" {
		t.Fatalf("refusal = %+v", msg)
	}
}
