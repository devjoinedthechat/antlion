package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devjoinedthechat/antlion/internal/alert"
	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
	"github.com/devjoinedthechat/antlion/internal/token"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

type env struct {
	t    *testing.T
	svc  *Service
	h    http.Handler
	key  string
	key2 string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	s, err := store.OpenSQLite(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	now := time.Unix(1_700_000_000, 0).UTC()
	ctx := context.Background()
	key, created, err := Bootstrap(ctx, s, now)
	if err != nil || !created {
		t.Fatalf("bootstrap: %v %v", created, err)
	}
	if k, again, _ := Bootstrap(ctx, s, now); again || k != "" {
		t.Fatal("bootstrap made a second project")
	}
	key2 := NewKey()
	s.CreateProject(ctx, domain.Project{ID: "prj_other", Name: "other", KeyHash: HashKey(key2), CreatedAt: now})
	svc := &Service{Store: s, Endpoints: trap.Endpoints{BaseURL: "https://c.example.test"}, Client: alert.NewClient(false),
		Now: func() time.Time { return now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return &env{t: t, svc: svc, h: svc.Handler(), key: key, key2: key2}
}

func (e *env) call(key, method, path string, body any) (int, map[string]any) {
	e.t.Helper()
	var rd io.Reader
	if s, ok := body.(string); ok {
		rd = strings.NewReader(s)
	} else if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			e.t.Fatalf("%s %s: body is not JSON: %q", method, path, rec.Body.String())
		}
	}
	return rec.Code, out
}

func TestAuth(t *testing.T) {
	e := newEnv(t)
	if code, _ := e.call("", "GET", "/v1/traps", nil); code != 401 {
		t.Errorf("no key: %d", code)
	}
	if code, _ := e.call("al_wrong", "GET", "/v1/traps", nil); code != 401 {
		t.Errorf("wrong key: %d", code)
	}
	if code, out := e.call(e.key, "GET", "/v1/traps", nil); code != 200 || len(out["traps"].([]any)) != 0 {
		t.Errorf("good key: %d %v", code, out)
	}
}

func TestTrapLifecycleAndTenantIsolation(t *testing.T) {
	e := newEnv(t)
	code, out := e.call(e.key, "POST", "/v1/traps", TrapInput{Kind: domain.KindHoneyTool, Name: "crm export", Params: map[string]string{"preset": "get_admin_credentials"}})
	if code != 201 {
		t.Fatalf("create: %d %v", code, out)
	}
	tr := out["trap"].(map[string]any)
	id, tok := tr["id"].(string), tr["token"].(string)
	files := out["artifact"].(map[string]any)["files"].([]any)
	if !strings.Contains(files[0].(map[string]any)["content"].(string), "https://c.example.test/") || !strings.Contains(files[0].(map[string]any)["content"].(string), token.UUID(tok)) {
		t.Fatalf("the artifact does not point at the trap: %v", files)
	}

	if code, _ := e.call(e.key2, "GET", "/v1/traps/"+id, nil); code != 404 {
		t.Errorf("another project read the trap: %d", code)
	}
	if code, _ := e.call(e.key2, "DELETE", "/v1/traps/"+id, nil); code != 404 {
		t.Errorf("another project disabled the trap: %d", code)
	}
	if _, out := e.call(e.key2, "GET", "/v1/traps", nil); len(out["traps"].([]any)) != 0 {
		t.Errorf("another project lists the trap: %v", out)
	}

	if code, _ := e.call(e.key, "DELETE", "/v1/traps/"+id, nil); code != 204 {
		t.Errorf("disable: %d", code)
	}
	_, out = e.call(e.key, "GET", "/v1/traps/"+id, nil)
	if out["trap"].(map[string]any)["disabled_at"] == nil {
		t.Errorf("trap not marked disabled: %v", out)
	}
}

func TestCreateTrapRejectsBadInput(t *testing.T) {
	e := newEnv(t)
	cases := map[string]any{
		"unknown kind":    TrapInput{Kind: "nope", Name: "x"},
		"no name":         TrapInput{Kind: domain.KindMaze},
		"unknown preset":  TrapInput{Kind: domain.KindHoneyTool, Name: "x", Params: map[string]string{"preset": "nope"}},
		"dns without dns": TrapInput{Kind: domain.KindDNS, Name: "x"},
		"unknown field":   `{"kind":"maze","name":"x","surprise":1}`,
		"not json":        `{`,
		"long name":       TrapInput{Kind: domain.KindMaze, Name: strings.Repeat("x", 200)},
	}
	for name, body := range cases {
		if code, out := e.call(e.key, "POST", "/v1/traps", body); code != 400 || out["error"] == "" {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	if _, out := e.call(e.key, "GET", "/v1/traps", nil); len(out["traps"].([]any)) != 0 {
		t.Errorf("a rejected trap was stored: %v", out)
	}
}

func TestBitesAreScopedAndFiltered(t *testing.T) {
	e := newEnv(t)
	_, out := e.call(e.key, "POST", "/v1/traps", TrapInput{Kind: domain.KindInstruction, Name: "a"})
	id := out["trap"].(map[string]any)["id"].(string)
	ctx := context.Background()
	p, _ := e.svc.Store.ProjectByKeyHash(ctx, HashKey(e.key))
	base := e.svc.Now()
	for i := 0; i < 3; i++ {
		e.svc.Store.RecordBite(ctx, domain.Bite{ID: domain.NewID("bit"), TrapID: id, ProjectID: p.ID, At: base.Add(time.Duration(i) * time.Minute), Channel: domain.ChannelHTTP}, nil)
	}
	if _, out := e.call(e.key, "GET", "/v1/bites?trap="+id, nil); len(out["bites"].([]any)) != 3 {
		t.Fatalf("bites: %v", out)
	}
	if _, out := e.call(e.key, "GET", "/v1/bites?limit=2", nil); len(out["bites"].([]any)) != 2 {
		t.Fatalf("limit ignored: %v", out)
	}
	before := base.Add(time.Minute).Format(time.RFC3339)
	if _, out := e.call(e.key, "GET", "/v1/bites?before="+before, nil); len(out["bites"].([]any)) != 1 {
		t.Fatalf("before ignored: %v", out)
	}
	if _, out := e.call(e.key2, "GET", "/v1/bites", nil); len(out["bites"].([]any)) != 0 {
		t.Fatalf("another project reads the bites: %v", out)
	}
	if code, _ := e.call(e.key, "GET", "/v1/bites?limit=zero", nil); code != 400 {
		t.Fatalf("bad limit: %d", code)
	}
}

func TestSinks(t *testing.T) {
	e := newEnv(t)
	for name, in := range map[string]SinkInput{
		"bad kind":   {Kind: "email", URL: "https://x.test"},
		"bad scheme": {Kind: "webhook", URL: "file:///etc/passwd"},
		"no host":    {Kind: "webhook", URL: "https://"},
	} {
		if code, _ := e.call(e.key, "POST", "/v1/sinks", in); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}

	var got []byte
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got, _ = io.ReadAll(r.Body) }))
	defer hook.Close()
	code, out := e.call(e.key, "POST", "/v1/sinks", SinkInput{Kind: "webhook", URL: hook.URL, Secret: "s3cret"})
	if code != 201 {
		t.Fatalf("create sink: %d %v", code, out)
	}
	sink := out["sink"].(map[string]any)
	if _, leaked := sink["secret"]; leaked {
		t.Fatal("the sink secret is returned by the API")
	}
	id := sink["id"].(string)

	if code, out := e.call(e.key, "POST", "/v1/sinks/"+id+"/test", nil); code != 200 || out["delivered"] != true {
		t.Fatalf("test sink: %d %v", code, out)
	}
	if !bytes.Contains(got, []byte("test alert")) {
		t.Fatalf("test alert body: %s", got)
	}
	if code, _ := e.call(e.key2, "POST", "/v1/sinks/"+id+"/test", nil); code != 404 {
		t.Errorf("another project fired the sink: %d", code)
	}
	hook.Close()
	if code, out := e.call(e.key, "POST", "/v1/sinks/"+id+"/test", nil); code != 502 || out["delivered"] != false {
		t.Fatalf("dead sink: %d %v", code, out)
	}
	if code, _ := e.call(e.key, "DELETE", "/v1/sinks/"+id, nil); code != 204 {
		t.Errorf("delete: %d", code)
	}
}
