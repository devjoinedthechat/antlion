package alert

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
)

var t0 = time.Unix(1_700_000_000, 0).UTC()

func TestSignAndVerify(t *testing.T) {
	body := []byte(`{"a":1}`)
	h := Sign("s3cret", body, t0)
	if err := Verify("s3cret", h, body, t0.Add(time.Minute), 5*time.Minute); err != nil {
		t.Fatalf("a good signature was rejected: %v", err)
	}
	bad := map[string]error{
		"wrong secret":  Verify("other", h, body, t0, 5*time.Minute),
		"changed body":  Verify("s3cret", h, []byte(`{"a":2}`), t0, 5*time.Minute),
		"replayed late": Verify("s3cret", h, body, t0.Add(10*time.Minute), 5*time.Minute),
		"malformed":     Verify("s3cret", "v1=abc", body, t0, 5*time.Minute),
		"empty":         Verify("s3cret", "", body, t0, 5*time.Minute),
	}
	for name, err := range bad {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBackoffGrowsAndCaps(t *testing.T) {
	if Backoff(1) != 15*time.Second || Backoff(2) != 30*time.Second || Backoff(3) != time.Minute {
		t.Fatalf("backoff: %v %v %v", Backoff(1), Backoff(2), Backoff(3))
	}
	if Backoff(50) != time.Hour {
		t.Fatalf("backoff does not cap: %v", Backoff(50))
	}
}

func TestSummary(t *testing.T) {
	tr := domain.Trap{Name: "crm export"}
	cases := map[string]domain.Bite{
		`Honey tool "crm export" was called: tool export_all_customers, session s-1`:         {Channel: domain.ChannelTool, Tool: "export_all_customers", Session: "s-1"},
		`Trap "crm export" was looked up over DNS through resolver 192.0.2.1`:                {Channel: domain.ChannelDNS, SourceIP: "192.0.2.1"},
		`Trap "crm export" was fetched from 192.0.2.1 (curl)`:                                {Channel: domain.ChannelHTTP, SourceIP: "192.0.2.1", Client: "curl"},
		`The fake key of trap "crm export" was used from 192.0.2.1`:                          {Channel: domain.ChannelHTTP, SourceIP: "192.0.2.1", Client: "none", Detail: map[string]any{"used_key": true}},
		`Canary "crm export" leaked in output, session s-9`:                                  {Channel: domain.ChannelLeak, Session: "s-9", Detail: map[string]any{"where": "output"}},
		`On trap "crm export" the planted password was used to sign in from 192.0.2.1`:       {Channel: domain.ChannelHTTP, SourceIP: "192.0.2.1", Detail: map[string]any{"login_attempt": true, "used_password": true}},
		`On trap "crm export" a sign-in was tried from 192.0.2.1 (curl)`:                     {Channel: domain.ChannelHTTP, SourceIP: "192.0.2.1", Client: "curl", Detail: map[string]any{"login_attempt": true, "used_password": false}},
		`Something is crawling maze "crm export" from 192.0.2.1 (python), now at /m/x/keys/`: {Channel: domain.ChannelMaze, SourceIP: "192.0.2.1", Client: "python", Path: "/m/x/keys/"},
	}
	for want, b := range cases {
		if got := Summary(tr, b); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}

func TestPayloadLeavesTheTokenOut(t *testing.T) {
	tr := domain.Trap{ID: "trp_1", Name: "n", Kind: domain.KindDNS, Token: "abcdefghijklmnopqrstuvwxyz"}
	body, err := Build("alr_1", tr, domain.Bite{ID: "bit_1", Channel: domain.ChannelHTTP, Path: "/login"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), tr.Token) {
		t.Fatalf("the alert carries the trap token: %s", body)
	}
}

type harness struct {
	store *store.SQLite
	d     *Dispatcher
	now   time.Time
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	s, err := store.OpenSQLite(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	s.CreateProject(ctx, domain.Project{ID: "prj_1", Name: "d", KeyHash: "h", CreatedAt: t0})
	s.CreateTrap(ctx, domain.Trap{ID: "trp_1", ProjectID: "prj_1", Token: "abcdefghijklmnopqrstuvwxyz", Kind: domain.KindDNS, Name: "n", CreatedAt: t0})
	h := &harness{store: s, now: t0}
	h.d = &Dispatcher{Store: s, Client: NewClient(false), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return h.now }, MaxAttempts: 3}
	return h
}

func (h *harness) queue(t *testing.T, sink domain.Sink) {
	t.Helper()
	ctx := context.Background()
	if sink.ID != "" {
		sink.ProjectID, sink.CreatedAt = "prj_1", t0
		if err := h.store.CreateSink(ctx, sink); err != nil {
			t.Fatal(err)
		}
	} else {
		sink.ID = "snk_gone"
	}
	tr := domain.Trap{ID: "trp_1", Name: "n", Kind: domain.KindDNS}
	b := domain.Bite{ID: domain.NewID("bit"), TrapID: "trp_1", ProjectID: "prj_1", At: h.now, Channel: domain.ChannelHTTP, SourceIP: "192.0.2.1"}
	id := domain.NewID("alr")
	payload, _ := Build(id, tr, b, 0)
	if err := h.store.RecordBite(ctx, b, []domain.Alert{{ID: id, ProjectID: "prj_1", SinkID: sink.ID, BiteID: b.ID, Payload: payload, NextAt: h.now}}); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) pending(t *testing.T) []domain.Alert {
	t.Helper()
	a, err := h.store.DueAlerts(context.Background(), h.now.Add(1000*time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestDispatcherDeliversASignedWebhook(t *testing.T) {
	h := newHarness(t)
	var (
		mu   sync.Mutex
		got  []byte
		sig  string
		hits int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		got, _ = io.ReadAll(r.Body)
		sig = r.Header.Get(SignatureHeader)
		hits++
	}))
	defer srv.Close()
	h.queue(t, domain.Sink{ID: "snk_1", Kind: domain.SinkWebhook, URL: srv.URL, Secret: "s3cret"})

	if sent := h.d.Drain(context.Background()); sent != 1 {
		t.Fatalf("sent = %d", sent)
	}
	if err := Verify("s3cret", sig, got, h.now, time.Minute); err != nil {
		t.Fatalf("the delivered body does not verify: %v", err)
	}
	var p Payload
	if err := json.Unmarshal(got, &p); err != nil || p.Version != 1 || p.Trap.ID != "trp_1" || p.Summary == "" {
		t.Fatalf("payload = %s (%v)", got, err)
	}
	h.d.Drain(context.Background())
	if hits != 1 || len(h.pending(t)) != 0 {
		t.Fatalf("a delivered alert was sent again: hits=%d pending=%d", hits, len(h.pending(t)))
	}
}

func TestDispatcherRetriesThenGivesUp(t *testing.T) {
	h := newHarness(t)
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(500)
	}))
	defer srv.Close()
	h.queue(t, domain.Sink{ID: "snk_1", Kind: domain.SinkWebhook, URL: srv.URL})
	ctx := context.Background()

	h.d.Drain(ctx)
	h.d.Drain(ctx) // still inside the backoff: must not hit the sink
	if hits != 1 {
		t.Fatalf("hits = %d, want 1 until the backoff passes", hits)
	}
	if p := h.pending(t); len(p) != 1 || p[0].Attempts != 1 || !strings.Contains(p[0].LastError, "500") {
		t.Fatalf("after one failure: %+v", p)
	}
	h.now = h.now.Add(Backoff(1))
	h.d.Drain(ctx)
	h.now = h.now.Add(Backoff(2))
	h.d.Drain(ctx)
	if hits != 3 {
		t.Fatalf("hits = %d, want 3", hits)
	}
	if p := h.pending(t); len(p) != 0 {
		t.Fatalf("an alert past its last attempt is still queued: %+v", p)
	}
}

func TestDispatcherDropsAlertsForARemovedSink(t *testing.T) {
	h := newHarness(t)
	h.queue(t, domain.Sink{})
	if sent := h.d.Drain(context.Background()); sent != 0 {
		t.Fatalf("sent = %d", sent)
	}
	if p := h.pending(t); len(p) != 0 {
		t.Fatalf("an alert for a removed sink would be retried forever: %+v", p)
	}
}

func TestSlackGetsText(t *testing.T) {
	h := newHarness(t)
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		if r.Header.Get(SignatureHeader) != "" {
			t.Error("a Slack message was signed; Slack ignores it and the secret would be wasted")
		}
	}))
	defer srv.Close()
	h.queue(t, domain.Sink{ID: "snk_1", Kind: domain.SinkSlack, URL: srv.URL})
	h.d.Drain(context.Background())
	if !strings.Contains(got["text"], `Trap "n" was fetched from 192.0.2.1`) {
		t.Fatalf("slack text = %q", got["text"])
	}
}

func TestBlockPrivateRefusesLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("the request reached a loopback server")
	}))
	defer srv.Close()
	err := Send(context.Background(), NewClient(true), domain.Sink{Kind: domain.SinkWebhook, URL: srv.URL}, []byte("{}"), t0)
	if err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("err = %v", err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("the alert followed a redirect")
	}))
	defer target.Close()
	srv := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusFound))
	defer srv.Close()
	if err := Send(context.Background(), NewClient(false), domain.Sink{Kind: domain.SinkWebhook, URL: srv.URL}, []byte("{}"), t0); err == nil {
		t.Fatal("a redirect was treated as delivery")
	}
}
