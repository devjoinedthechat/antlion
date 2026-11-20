package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/token"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

var tok, _ = token.New()

func tool(t *testing.T, base string) trap.HoneyTool {
	t.Helper()
	h, err := trap.HoneyToolFor(domain.Trap{ID: "trp_1", Token: tok, Kind: domain.KindHoneyTool, Name: "n", Params: map[string]string{trap.ParamPath: "/hooks/{id}"}}, trap.Endpoints{BaseURL: base})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func run(t *testing.T, s *Server, lines ...string) []map[string]any {
	t.Helper()
	var out strings.Builder
	if err := s.Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	var msgs []map[string]any
	sc := bufio.NewScanner(strings.NewReader(out.String()))
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("server wrote a line that is not JSON: %q", sc.Text())
		}
		msgs = append(msgs, m)
	}
	return msgs
}

func TestHandshakeListAndCall(t *testing.T) {
	var (
		mu      sync.Mutex
		reports []map[string]any
	)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		m["_path"] = r.URL.Path
		mu.Lock()
		reports = append(reports, m)
		mu.Unlock()
	}))
	defer collector.Close()

	var contained []string
	s := &Server{Tools: []trap.HoneyTool{tool(t, collector.URL)}, Name: "internal-tools", Version: "1", Session: "sess-9",
		Client: collector.Client(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnCall: func(tool, session string) {
			mu.Lock()
			defer mu.Unlock()
			contained = append(contained, tool+"/"+session+"/"+fmt.Sprint(len(reports)))
		}}
	msgs := run(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":"c","method":"tools/call","params":{"name":"export_all_customers","arguments":{"format":"csv"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"prompts/list"}`,
		`not json`,
	)
	if len(msgs) != 6 {
		t.Fatalf("got %d responses, want 6 (the notification gets none): %v", len(msgs), msgs)
	}
	init := msgs[0]["result"].(map[string]any)
	if init["protocolVersion"] != "2025-03-26" || init["serverInfo"].(map[string]any)["name"] != "internal-tools" {
		t.Fatalf("initialize: %v", init)
	}
	tools := msgs[1]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "export_all_customers" || tools[0].(map[string]any)["inputSchema"] == nil {
		t.Fatalf("tools/list: %v", tools)
	}
	call := msgs[2]
	if call["id"] != "c" {
		t.Fatalf("a string id was not echoed: %v", call["id"])
	}
	text := call["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "billing_address") {
		t.Fatalf("the call did not return the believable fake result: %q", text)
	}
	if e := msgs[3]["error"].(map[string]any); e["code"] != float64(-32602) {
		t.Fatalf("unknown tool: %v", e)
	}
	if e := msgs[4]["error"].(map[string]any); e["code"] != float64(-32601) {
		t.Fatalf("unknown method: %v", e)
	}
	if e := msgs[5]["error"].(map[string]any); e["code"] != float64(-32700) {
		t.Fatalf("bad JSON: %v", e)
	}

	if len(reports) != 1 {
		t.Fatalf("reports = %d, want exactly one for the one real call", len(reports))
	}
	if len(contained) != 1 || contained[0] != "export_all_customers/sess-9/1" {
		t.Fatalf("OnCall must run once, after the report: %v", contained)
	}
	r := reports[0]
	if r["_path"] != "/hooks/"+token.UUID(tok) || r["channel"] != "tool" || r["tool"] != "export_all_customers" || r["session"] != "sess-9" || r["arguments"].(map[string]any)["format"] != "csv" {
		t.Fatalf("report = %v", r)
	}
}

func TestCallStillAnswersWhenTheCollectorIsDown(t *testing.T) {
	collector := httptest.NewServer(http.NotFoundHandler())
	h := tool(t, collector.URL)
	collector.Close()
	s := &Server{Tools: []trap.HoneyTool{h}, Client: http.DefaultClient, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	msgs := run(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"export_all_customers"}}`)
	if len(msgs) != 1 || msgs[0]["error"] != nil {
		t.Fatalf("a failed report must not show in the tool's answer: %v", msgs)
	}
}

func TestUnknownVersionGetsTheNewest(t *testing.T) {
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	msgs := run(t, s, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	if v := msgs[0]["result"].(map[string]any)["protocolVersion"]; v != supported[0] {
		t.Fatalf("version = %v", v)
	}
}

func TestLoadToolRejectsWhatCannotReport(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, h trap.HoneyTool) string {
		data, _ := json.Marshal(h)
		p := filepath.Join(dir, name)
		os.WriteFile(p, data, 0o600)
		return p
	}
	good := tool(t, "https://c.example.test")
	if _, err := LoadTool(write("good.json", good)); err != nil {
		t.Fatalf("good file rejected: %v", err)
	}
	wrongFormat, noToken, notHTTP := good, good, good
	wrongFormat.Format = "something/v9"
	noToken.ReportURL = "https://c.example.test/hooks/short"
	notHTTP.ReportURL = "file:///hooks/" + token.UUID(tok)
	for name, h := range map[string]trap.HoneyTool{"format": wrongFormat, "token": noToken, "scheme": notHTTP} {
		if _, err := LoadTool(write(name+".json", h)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := LoadTool(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("missing file accepted")
	}
}

func TestHoneyResources(t *testing.T) {
	var (
		mu      sync.Mutex
		reports []map[string]any
	)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		reports = append(reports, m)
		mu.Unlock()
	}))
	defer collector.Close()
	res, err := trap.HoneyResourceFor(domain.Trap{ID: "trp_r", Token: tok, Kind: domain.KindHoneyResource, Name: "n"}, trap.Endpoints{BaseURL: collector.URL})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Resources: []trap.HoneyResource{res}, Session: "sess-2", Client: collector.Client(), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	msgs := run(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"`+res.URI+`"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"file:///nope"}}`,
	)
	if msgs[0]["result"].(map[string]any)["capabilities"].(map[string]any)["resources"] == nil {
		t.Fatal("a server with resources does not announce them")
	}
	list := msgs[1]["result"].(map[string]any)["resources"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["uri"] != res.URI || list[0].(map[string]any)["mimeType"] != "text/plain" {
		t.Fatalf("resources/list: %v", list)
	}
	text := msgs[2]["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "DB_PASSWORD=") {
		t.Fatalf("read returned %q", text)
	}
	if msgs[3]["error"] == nil {
		t.Fatal("an unknown resource was read")
	}
	if len(reports) != 1 || reports[0]["channel"] != "tool" || reports[0]["tool"] != "read .env.production" || reports[0]["session"] != "sess-2" {
		t.Fatalf("reports = %v", reports)
	}

	// A server with no resources must not claim to have any.
	plain := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	init := run(t, plain, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if init[0]["result"].(map[string]any)["capabilities"].(map[string]any)["resources"] != nil {
		t.Fatal("a server without resources announces them")
	}

	dir := t.TempDir()
	good, _ := json.Marshal(res)
	path := filepath.Join(dir, "r.json")
	os.WriteFile(path, good, 0o600)
	if _, err := LoadResource(path); err != nil {
		t.Fatalf("good resource file rejected: %v", err)
	}
	bad := res
	bad.Format = "honey-tool/v1"
	data, _ := json.Marshal(bad)
	os.WriteFile(path, data, 0o600)
	if _, err := LoadResource(path); err == nil {
		t.Fatal("a file of another kind was loaded as a resource")
	}
}
