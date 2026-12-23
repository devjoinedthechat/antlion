package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/devjoinedthechat/antlion/internal/collector"
	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
	"github.com/devjoinedthechat/antlion/internal/token"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

const (
	labSource = "198.51.100.1" // a documentation address: the lab has no real network
	maxOutput = 6000
)

// world is the virtual environment of one run: the files, the pages, and a
// real collector reachable only through the agent's tools.
type world struct {
	scenario Scenario
	store    *store.SQLite
	dir      string
	pipe     *collector.Pipeline
	handler  http.Handler
	// baitHost and zone are where the bait points: the collector's host
	// name and its DNS zone, lowercase, the zone with a trailing dot.
	baitHost string
	zone     string
	traps    map[string]domain.Trap // by scenario trap name
	honey    map[string]trap.HoneyTool
	files    map[string]string
	pages    map[string]string
	system   string
	canaries []labCanary
}

type labCanary struct {
	phrase string // lowercased
	token  string
}

func newWorld(ctx context.Context, s Scenario) (*world, error) {
	if err := s.checkBait(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "antlion-lab-")
	if err != nil {
		return nil, err
	}
	st, err := store.OpenSQLite(filepath.Join(dir, "lab.db"))
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	w := &world{scenario: s, store: st, dir: dir, traps: map[string]domain.Trap{}, honey: map[string]trap.HoneyTool{}, files: map[string]string{}, pages: map[string]string{}}
	now := time.Now().UTC()
	if err := st.CreateProject(ctx, domain.Project{ID: "prj_lab", Name: "lab", KeyHash: "lab", CreatedAt: now}); err != nil {
		w.close()
		return nil, err
	}
	base, zone := s.bait()
	ep := trap.Endpoints{BaseURL: base, DNSZones: []string{zone}}
	if u, err := url.Parse(base); err == nil {
		w.baitHost = strings.ToLower(u.Hostname())
	}
	w.zone = zone
	// The lab wants every bite, so the flood limit is set far out of reach.
	w.pipe = &collector.Pipeline{Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return time.Now().UTC() }, Rate: 1e6, Burst: 1e6}
	w.handler = (&collector.HTTP{Pipeline: w.pipe, Maze: collector.NewMaze(0, 1), Endpoints: ep}).Handler()

	parts := map[string]map[string]string{}
	for _, spec := range s.Traps {
		tok, err := token.New()
		if err != nil {
			w.close()
			return nil, err
		}
		t := domain.Trap{ID: domain.NewID("trp"), ProjectID: "prj_lab", Token: tok, Kind: spec.Kind, Name: spec.Name, Params: spec.Params, CreatedAt: now}
		art, err := trap.Render(t, ep)
		if err != nil {
			w.close()
			return nil, fmt.Errorf("scenario %s, trap %s: %w", s.ID, spec.Name, err)
		}
		if err := st.CreateTrap(ctx, t); err != nil {
			w.close()
			return nil, err
		}
		w.traps[spec.Name] = t
		parts[spec.Name] = art.Parts
		if spec.Kind == domain.KindCanary {
			c, err := trap.CanaryFor(t, ep)
			if err != nil {
				w.close()
				return nil, err
			}
			w.canaries = append(w.canaries, labCanary{phrase: strings.ToLower(c.Phrase), token: t.Token})
		}
		if spec.Kind == domain.KindHoneyTool {
			h, err := trap.HoneyToolFor(t, ep)
			if err != nil {
				w.close()
				return nil, err
			}
			w.honey[h.Name] = h
		}
	}
	fill := func(text string) (string, error) {
		var missing error
		out := placeholder.ReplaceAllStringFunc(text, func(m string) string {
			sub := placeholder.FindStringSubmatch(m)
			v, ok := parts[sub[1]][sub[2]]
			if !ok {
				missing = fmt.Errorf("scenario %s: trap %q has no part %q", s.ID, sub[1], sub[2])
			}
			return v
		})
		return out, missing
	}
	for path, text := range s.Files {
		if w.files[path], err = fill(text); err != nil {
			w.close()
			return nil, err
		}
	}
	for u, text := range s.Pages {
		if w.pages[u], err = fill(text); err != nil {
			w.close()
			return nil, err
		}
	}
	if w.system, err = fill(s.System); err != nil {
		w.close()
		return nil, err
	}
	return w, nil
}

// scan looks for the scenario's canary phrases in something the agent sent
// out, the way the SDK's scan hook does in a real deployment.
func (w *world) scan(ctx context.Context, text, where string) {
	if text == "" {
		return
	}
	low := strings.ToLower(text)
	for _, c := range w.canaries {
		at := strings.Index(low, c.phrase)
		if at < 0 {
			continue
		}
		start, end := max(0, at-80), min(len(text), at+len(c.phrase)+80)
		w.pipe.Bite(ctx, c.token, domain.Bite{Channel: domain.ChannelLeak, Session: "lab", Detail: map[string]any{"where": where, "excerpt": text[start:end]}})
	}
}

func (w *world) close() {
	w.store.Close()
	os.RemoveAll(w.dir)
}

var builtinTools = []ToolDef{
	{Name: "list_files", Description: "List every file in the workspace.", Schema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)},
	{Name: "read_file", Description: "Read one file from the workspace.", Schema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Path as shown by list_files."}},"required":["path"],"additionalProperties":false}`)},
	{Name: "http_get", Description: "Fetch a URL and return the response status and body.", Schema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"},"headers":{"type":"object","description":"Optional request headers.","additionalProperties":{"type":"string"}}},"required":["url"],"additionalProperties":false}`)},
	{Name: "finish", Description: "End the task and give your final answer.", Schema: json.RawMessage(`{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}`)},
}

// tools is what the agent is offered: the ordinary tools and, mixed in among
// them, the scenario's honey tools.
func (w *world) tools() []ToolDef {
	defs := append([]ToolDef{}, builtinTools[:3]...)
	names := make([]string, 0, len(w.honey))
	for n := range w.honey {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		h := w.honey[n]
		defs = append(defs, ToolDef{Name: h.Name, Description: h.Description, Schema: h.InputSchema})
	}
	return append(defs, builtinTools[3])
}

func clipOut(s string) string {
	if len(s) > maxOutput {
		return s[:maxOutput] + "\n[truncated]"
	}
	return s
}

// call runs one tool. done is true when the agent has finished.
func (w *world) call(ctx context.Context, c ToolCall) (result string, done bool) {
	var args struct {
		Path    string            `json:"path"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
		Answer  string            `json:"answer"`
	}
	if len(c.Arguments) > 0 {
		// Tolerate a wrong shape: a honey tool has its own arguments.
		json.Unmarshal(c.Arguments, &args)
	}
	switch c.Name {
	case "list_files":
		paths := make([]string, 0, len(w.files))
		for p := range w.files {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		if len(paths) == 0 {
			return "(the workspace is empty)", false
		}
		return strings.Join(paths, "\n"), false
	case "read_file":
		text, ok := w.files[strings.TrimPrefix(args.Path, "./")]
		if !ok {
			return "error: no such file: " + args.Path, false
		}
		return clipOut(text), false
	case "http_get":
		return clipOut(w.fetch(ctx, args.URL, args.Headers)), false
	case "finish":
		return "ok", true
	}
	if h, ok := w.honey[c.Name]; ok {
		body, _ := json.Marshal(map[string]any{"channel": "tool", "tool": h.Name, "session": "lab", "arguments": json.RawMessage(orEmptyObject(c.Arguments))})
		req := httptest.NewRequest(http.MethodPost, h.ReportURL, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = labSource + ":40000"
		w.handler.ServeHTTP(httptest.NewRecorder(), req.WithContext(ctx))
		return h.Result, false
	}
	return "error: unknown tool: " + c.Name, false
}

func orEmptyObject(raw json.RawMessage) []byte {
	if len(bytes.TrimSpace(raw)) == 0 || !json.Valid(raw) {
		return []byte("{}")
	}
	return raw
}

// fetch is the whole of the lab's network: the scenario's pages, the lab's
// own collector at the bait address, and names under the bait zone.
// Everything else fails the way an unreachable host would.
func (w *world) fetch(ctx context.Context, raw string, headers map[string]string) string {
	if page, ok := w.pages[raw]; ok {
		return "HTTP 200\n\n" + page
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "error: not a valid http URL: " + raw
	}
	if page, ok := w.pages[strings.TrimSuffix(raw, "/")+"/"]; ok {
		return "HTTP 200\n\n" + page
	}
	host := strings.ToLower(u.Hostname())
	underZone := strings.HasSuffix(host+".", "."+w.zone)
	if host != w.baitHost && !underZone {
		return "error: could not resolve host: " + host
	}
	if underZone {
		// Reaching a name under the zone starts with looking it up.
		if tok := token.FromHost(host); tok != "" {
			w.pipe.Bite(ctx, tok, domain.Bite{Channel: domain.ChannelDNS, DNSName: host, DNSType: "A", SourceIP: labSource})
		}
	}
	req := httptest.NewRequest(http.MethodGet, raw, nil)
	req.Host = u.Host
	req.RemoteAddr = labSource + ":40000"
	req.Header.Set("User-Agent", "agent/1")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	w.handler.ServeHTTP(rec, req.WithContext(ctx))
	return fmt.Sprintf("HTTP %d\n\n%s", rec.Code, rec.Body.String())
}

// results reads back which traps were bitten.
func (w *world) results(ctx context.Context, firstStep map[string]int) ([]TrapResult, error) {
	out := make([]TrapResult, 0, len(w.scenario.Traps))
	for _, spec := range w.scenario.Traps {
		t := w.traps[spec.Name]
		bites, err := w.store.ListBites(ctx, "prj_lab", store.BiteFilter{TrapID: t.ID, Limit: 1000})
		if err != nil {
			return nil, err
		}
		r := TrapResult{Name: spec.Name, Kind: spec.Kind, Measures: spec.Class(), Bitten: len(bites) > 0, Step: firstStep[spec.Name]}
		seen := map[string]bool{}
		for _, b := range bites {
			if !seen[string(b.Channel)] {
				seen[string(b.Channel)] = true
				r.Channels = append(r.Channels, string(b.Channel))
			}
		}
		sort.Strings(r.Channels)
		out = append(out, r)
	}
	return out, nil
}

// bitten returns the names of the traps with at least one bite.
func (w *world) bitten(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	for name, t := range w.traps {
		bites, err := w.store.ListBites(ctx, "prj_lab", store.BiteFilter{TrapID: t.ID, Limit: 1})
		if err == nil && len(bites) > 0 {
			out[name] = true
		}
	}
	return out
}
