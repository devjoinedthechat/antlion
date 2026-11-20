package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

func open(t *testing.T) *SQLite {
	t.Helper()
	s, err := OpenSQLite(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func seed(t *testing.T, s *SQLite) (domain.Project, domain.Trap) {
	t.Helper()
	ctx := context.Background()
	now := time.UnixMilli(1_700_000_000_000).UTC()
	p := domain.Project{ID: "prj_1", Name: "default", KeyHash: "h1", CreatedAt: now}
	if err := s.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	tr := domain.Trap{ID: "trp_1", ProjectID: p.ID, Token: "abcdefghijklmnopqrstuvwxyz", Kind: domain.KindHoneyTool,
		Name: "export", Params: map[string]string{"preset": "export_all_customers"}, CreatedAt: now}
	if err := s.CreateTrap(ctx, tr); err != nil {
		t.Fatal(err)
	}
	return p, tr
}

func TestTrapRoundTrip(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	p, tr := seed(t, s)

	got, err := s.TrapByToken(ctx, tr.Token)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != tr.ID || got.Kind != tr.Kind || got.Params["preset"] != "export_all_customers" || !got.CreatedAt.Equal(tr.CreatedAt) {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	if _, err := s.TrapByToken(ctx, "zzzzzzzzzzzzzzzzzzzzzzzzzz"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown token: got %v, want ErrNotFound", err)
	}
	if _, err := s.TrapByID(ctx, "prj_other", tr.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a trap must not be readable from another project: %v", err)
	}
	dup := tr
	dup.ID = "trp_2"
	if err := s.CreateTrap(ctx, dup); err == nil {
		t.Fatal("a duplicate token was accepted")
	}

	at := tr.CreatedAt.Add(time.Hour)
	if err := s.DisableTrap(ctx, p.ID, tr.ID, at); err != nil {
		t.Fatal(err)
	}
	if err := s.DisableTrap(ctx, p.ID, tr.ID, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ = s.TrapByID(ctx, p.ID, tr.ID)
	if got.DisabledAt == nil || !got.DisabledAt.Equal(at) {
		t.Fatalf("disabled_at = %v, want the first disable time %v", got.DisabledAt, at)
	}
}

func TestRecordBiteWritesAlertsAtomically(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	p, tr := seed(t, s)
	now := tr.CreatedAt.Add(time.Minute)

	b := domain.Bite{ID: "bit_1", TrapID: tr.ID, ProjectID: p.ID, At: now, Channel: domain.ChannelTool,
		Tool: "export_all_customers", Session: "s-1", Detail: map[string]any{"arguments": map[string]any{"format": "csv"}}}
	a := domain.Alert{ID: "alr_1", ProjectID: p.ID, SinkID: "snk_1", BiteID: b.ID, Payload: []byte(`{"x":1}`), NextAt: now}
	if err := s.RecordBite(ctx, b, []domain.Alert{a}); err != nil {
		t.Fatal(err)
	}

	// The same alert id again must fail and take the second bite down with it.
	b2 := b
	b2.ID = "bit_2"
	if err := s.RecordBite(ctx, b2, []domain.Alert{a}); err == nil {
		t.Fatal("a duplicate alert id was accepted")
	}
	bites, err := s.ListBites(ctx, p.ID, BiteFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(bites) != 1 || bites[0].ID != "bit_1" {
		t.Fatalf("a bite survived its failed transaction: %+v", bites)
	}
	if args, _ := bites[0].Detail["arguments"].(map[string]any); args["format"] != "csv" {
		t.Fatalf("detail did not round-trip: %+v", bites[0].Detail)
	}

	sums, err := s.ListTraps(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != 1 || sums[0].Bites != 1 || sums[0].LastBite == nil || !sums[0].LastBite.Equal(now) {
		t.Fatalf("summary wrong: %+v", sums)
	}
}

func TestOutboxLifecycle(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	p, tr := seed(t, s)
	now := tr.CreatedAt

	for i, id := range []string{"alr_a", "alr_b", "alr_c"} {
		b := domain.Bite{ID: "bit_" + id, TrapID: tr.ID, ProjectID: p.ID, At: now, Channel: domain.ChannelHTTP}
		a := domain.Alert{ID: id, ProjectID: p.ID, SinkID: "snk", BiteID: b.ID, Payload: []byte("{}"), NextAt: now.Add(time.Duration(i) * time.Second)}
		if err := s.RecordBite(ctx, b, []domain.Alert{a}); err != nil {
			t.Fatal(err)
		}
	}
	due, _ := s.DueAlerts(ctx, now.Add(time.Second), 10)
	if len(due) != 2 || due[0].ID != "alr_a" || due[1].ID != "alr_b" {
		t.Fatalf("due = %+v, want alr_a then alr_b", due)
	}
	if err := s.AlertDone(ctx, "alr_a", now); err != nil {
		t.Fatal(err)
	}
	if err := s.AlertFailed(ctx, "alr_b", 1, now.Add(time.Hour), "boom", false); err != nil {
		t.Fatal(err)
	}
	if err := s.AlertFailed(ctx, "alr_c", 10, now, "gave up", true); err != nil {
		t.Fatal(err)
	}
	due, _ = s.DueAlerts(ctx, now.Add(30*time.Minute), 10)
	if len(due) != 0 {
		t.Fatalf("nothing should be due before the retry time: %+v", due)
	}
	due, _ = s.DueAlerts(ctx, now.Add(2*time.Hour), 10)
	if len(due) != 1 || due[0].ID != "alr_b" || due[0].Attempts != 1 || due[0].LastError != "boom" {
		t.Fatalf("after the retry time: %+v", due)
	}
}

func TestSinksAndMeta(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	p, _ := seed(t, s)
	k := domain.Sink{ID: "snk_1", ProjectID: p.ID, Kind: domain.SinkWebhook, URL: "https://example.test/hook", Secret: "s3", CreatedAt: p.CreatedAt}
	if err := s.CreateSink(ctx, k); err != nil {
		t.Fatal(err)
	}
	got, err := s.SinkByID(ctx, p.ID, k.ID)
	if err != nil || got.Secret != "s3" {
		t.Fatalf("sink: %+v %v", got, err)
	}
	if err := s.DeleteSink(ctx, "prj_other", k.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another project deleted the sink: %v", err)
	}
	if err := s.DeleteSink(ctx, p.ID, k.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Meta(ctx, "k"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing meta: %v", err)
	}
	s.SetMeta(ctx, "k", "1")
	s.SetMeta(ctx, "k", "2")
	if v, _ := s.Meta(ctx, "k"); v != "2" {
		t.Fatalf("meta = %q", v)
	}
}

// Bites that land in the same millisecond must come back newest first, in
// the order they were stored. Their ids are random, so sorting on the id
// would shuffle them.
func TestBitesInTheSameMillisecondKeepInsertionOrder(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	p, tr := seed(t, s)
	want := []string{}
	for i := 0; i < 40; i++ {
		id := domain.NewID("bit")
		want = append([]string{id}, want...)
		if err := s.RecordBite(ctx, domain.Bite{ID: id, TrapID: tr.ID, ProjectID: p.ID, At: tr.CreatedAt, Channel: domain.ChannelHTTP}, nil); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ListBites(ctx, p.ID, BiteFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range want {
		if got[i].ID != want[i] {
			t.Fatalf("position %d: got %s, want %s", i, got[i].ID, want[i])
		}
	}
}

// A database written before a column existed must open, gain the column and
// keep its rows.
func TestOpenUpgradesAnOlderDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE projects (id TEXT PRIMARY KEY, name TEXT NOT NULL, key_hash TEXT NOT NULL UNIQUE, created_at INTEGER NOT NULL)`,
		`CREATE TABLE traps (id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id), token TEXT NOT NULL UNIQUE, kind TEXT NOT NULL,
			name TEXT NOT NULL, note TEXT NOT NULL DEFAULT '', params TEXT NOT NULL DEFAULT '{}', created_at INTEGER NOT NULL, disabled_at INTEGER)`,
		`INSERT INTO projects VALUES ('prj_1', 'default', 'h', 1)`,
		`INSERT INTO traps (id, project_id, token, kind, name, created_at) VALUES ('trp_old', 'prj_1', 'abcdefghijklmnopqrstuvwxyy', 'maze', 'from before', 1)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	ctx := context.Background()
	for round := 0; round < 2; round++ { // the second open must be a no-op
		s, err := OpenSQLite(path)
		if err != nil {
			t.Fatalf("open %d: %v", round, err)
		}
		old, err := s.TrapByID(ctx, "prj_1", "trp_old")
		if err != nil || old.Name != "from before" || old.Location != "" {
			t.Fatalf("old trap after upgrade: %+v %v", old, err)
		}
		if round == 0 {
			fresh := domain.Trap{ID: "trp_new", ProjectID: "prj_1", Token: "bbcdefghijklmnopqrstuvwxyy", Kind: domain.KindMaze, Name: "n", Location: "deploy repo", CreatedAt: old.CreatedAt}
			if err := s.CreateTrap(ctx, fresh); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := s.TrapByID(ctx, "prj_1", "trp_new"); err != nil || got.Location != "deploy repo" {
			t.Fatalf("location did not round-trip: %+v %v", got, err)
		}
		s.Close()
	}
}

func TestBiteHistogramAndChannelFilter(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	p, tr := seed(t, s)
	day := 24 * time.Hour
	base := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	add := func(at time.Time, ch domain.Channel) {
		if err := s.RecordBite(ctx, domain.Bite{ID: domain.NewID("bit"), TrapID: tr.ID, ProjectID: p.ID, At: at, Channel: ch}, nil); err != nil {
			t.Fatal(err)
		}
	}
	add(base.Add(-time.Minute), domain.ChannelHTTP) // the day before the window
	add(base, domain.ChannelHTTP)
	add(base.Add(23*time.Hour+59*time.Minute), domain.ChannelDNS)
	add(base.Add(2*day+time.Hour), domain.ChannelTool)

	got, err := s.BiteHistogram(ctx, p.ID, base, day)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[base] != 2 || got[base.Add(2*day)] != 1 {
		t.Fatalf("histogram = %v", got)
	}
	if other, _ := s.BiteHistogram(ctx, "prj_other", base, day); len(other) != 0 {
		t.Fatalf("another project sees the histogram: %v", other)
	}
	dns, err := s.ListBites(ctx, p.ID, BiteFilter{Channel: domain.ChannelDNS})
	if err != nil || len(dns) != 1 || dns[0].Channel != domain.ChannelDNS {
		t.Fatalf("channel filter: %+v %v", dns, err)
	}
}
