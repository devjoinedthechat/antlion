package store

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

func addBites(t *testing.T, s *SQLite, trapID string, n int, at time.Time) {
	t.Helper()
	for i := 0; i < n; i++ {
		// Two bites share each millisecond, so the cutoff has ties to break.
		b := domain.Bite{ID: domain.NewID("bit"), TrapID: trapID, ProjectID: "prj_1", At: at.Add(time.Duration(i/2) * time.Millisecond), Channel: domain.ChannelHTTP}
		if err := s.RecordBite(context.Background(), b, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func biteIDs(t *testing.T, s *SQLite, trapID string) []string {
	t.Helper()
	bites, err := s.ListBites(context.Background(), "prj_1", BiteFilter{TrapID: trapID, Limit: 10000})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(bites))
	for i, b := range bites {
		ids[i] = b.ID
	}
	return ids
}

func TestPruneKeepsTheNewestBitesOfEachTrap(t *testing.T) {
	defer func(n int) { pruneBatch = n }(pruneBatch)
	pruneBatch = 7 // several batches for one trap
	s := open(t)
	ctx := context.Background()
	_, tr := seed(t, s)
	other := domain.Trap{ID: "trp_2", ProjectID: "prj_1", Token: "bbcdefghijklmnopqrstuvwxyz", Kind: domain.KindDNS, Name: "quiet", CreatedAt: tr.CreatedAt}
	if err := s.CreateTrap(ctx, other); err != nil {
		t.Fatal(err)
	}
	now := tr.CreatedAt
	addBites(t, s, tr.ID, 41, now)
	addBites(t, s, other.ID, 6, now)
	newest := biteIDs(t, s, tr.ID)[:10]

	got, err := s.Prune(ctx, Retention{MaxBitesPerTrap: 10}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bites != 31 {
		t.Fatalf("pruned %d bites, want 31", got.Bites)
	}
	kept := biteIDs(t, s, tr.ID)
	if len(kept) != 10 {
		t.Fatalf("kept %d bites, want 10", len(kept))
	}
	for i := range kept {
		if kept[i] != newest[i] {
			t.Fatalf("kept %v, want the newest %v", kept, newest)
		}
	}
	if n := len(biteIDs(t, s, other.ID)); n != 6 {
		t.Fatalf("a trap under the limit lost bites: %d of 6 left", n)
	}
	if got, _ := s.Prune(ctx, Retention{MaxBitesPerTrap: 10}, now); got.Bites != 0 {
		t.Fatalf("a second prune deleted %d more", got.Bites)
	}
	if got, _ := s.Prune(ctx, Retention{}, now); got != (Pruned{}) {
		t.Fatalf("zero retention pruned %+v", got)
	}
}

func TestPruneDeletesOnlyFinishedOldAlerts(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	p, tr := seed(t, s)
	now := tr.CreatedAt.Add(90 * 24 * time.Hour)
	old, recent := now.Add(-40*24*time.Hour), now.Add(-24*time.Hour)
	b := domain.Bite{ID: "bit_1", TrapID: tr.ID, ProjectID: p.ID, At: old, Channel: domain.ChannelHTTP}
	var alerts []domain.Alert
	for _, id := range []string{"alr_pending_old", "alr_retrying_old", "alr_done_old", "alr_dead_old", "alr_done_recent"} {
		alerts = append(alerts, domain.Alert{ID: id, ProjectID: p.ID, SinkID: "snk_1", BiteID: b.ID, Payload: []byte("{}"), NextAt: old})
	}
	if err := s.RecordBite(ctx, b, alerts); err != nil {
		t.Fatal(err)
	}
	s.AlertFailed(ctx, "alr_retrying_old", 3, old, "sink down", false)
	s.AlertDone(ctx, "alr_done_old", old)
	s.AlertFailed(ctx, "alr_dead_old", 12, old, "gave up", true)
	s.AlertDone(ctx, "alr_done_recent", recent)

	got, err := s.Prune(ctx, Retention{KeepAlerts: 30 * 24 * time.Hour}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Alerts != 2 {
		t.Fatalf("pruned %d alerts, want 2 (the old delivered and the old given-up one)", got.Alerts)
	}
	left := map[string]bool{}
	rows, err := s.db.Query(`SELECT id FROM alerts`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		rows.Scan(&id)
		left[id] = true
	}
	for _, id := range []string{"alr_pending_old", "alr_retrying_old", "alr_done_recent"} {
		if !left[id] {
			t.Errorf("%s was deleted", id)
		}
	}
	if due, _ := s.DueAlerts(ctx, now, 10); len(due) != 2 {
		t.Fatalf("alerts still owed: %d, want 2", len(due))
	}
}

func TestPruneWhileBitesArrive(t *testing.T) {
	defer func(n int) { pruneBatch = n }(pruneBatch)
	pruneBatch = 5
	s := open(t)
	ctx := context.Background()
	_, tr := seed(t, s)
	now := tr.CreatedAt
	addBites(t, s, tr.ID, 50, now)

	var wg sync.WaitGroup
	errs := make(chan error, 300)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			b := domain.Bite{ID: domain.NewID("bit"), TrapID: tr.ID, ProjectID: "prj_1", At: now.Add(time.Minute + time.Duration(i)*time.Millisecond), Channel: domain.ChannelHTTP}
			if err := s.RecordBite(ctx, b, nil); err != nil {
				errs <- err
			}
		}
	}()
	for i := 0; i < 20; i++ {
		if _, err := s.Prune(ctx, Retention{MaxBitesPerTrap: 20}, now); err != nil {
			errs <- err
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("a write failed while pruning: %v", err)
	}
	if _, err := s.Prune(ctx, Retention{MaxBitesPerTrap: 20}, now); err != nil {
		t.Fatal(err)
	}
	if n := len(biteIDs(t, s, tr.ID)); n != 20 {
		t.Fatalf("%d bites left, want 20", n)
	}
}

func TestSetProjectKeyHash(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	p, _ := seed(t, s)
	if err := s.SetProjectKeyHash(ctx, p.ID, "h2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectByKeyHash(ctx, "h1"); err != ErrNotFound {
		t.Fatalf("the old key hash still finds the project: %v", err)
	}
	if got, err := s.ProjectByKeyHash(ctx, "h2"); err != nil || got.ID != p.ID {
		t.Fatalf("new key hash: %+v %v", got, err)
	}
	if err := s.SetProjectKeyHash(ctx, "prj_none", "h3"); err != ErrNotFound {
		t.Fatalf("missing project: %v", err)
	}
	if all, err := s.Projects(ctx); err != nil || len(all) != 1 || all[0].ID != p.ID {
		t.Fatalf("projects = %+v %v", all, err)
	}
}
