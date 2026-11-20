package ui

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

func summary(id string, kind domain.Kind, loc string, bites int, at time.Time) domain.TrapSummary {
	return domain.TrapSummary{Trap: domain.Trap{ID: id, Kind: kind, Name: id, Location: loc, CreatedAt: at}, Bites: bites}
}

func TestBuildMapLayoutAndStates(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	off := now
	traps := []domain.TrapSummary{
		summary("tool", domain.KindHoneyTool, "support agent", 0, now),
		summary("key", domain.KindHoneyRecord, "deploy repo", 3, now),
		summary("old-key", domain.KindHoneyRecord, "", 1, now),
		summary("notice", domain.KindInstruction, "deploy repo", 0, now.Add(time.Second)),
		summary("link", domain.KindHiddenLink, "Deploy repo", 0, now),
		summary("maze", domain.KindMaze, "edge", 0, now),
	}
	traps[5].DisabledAt = &off
	bites := []domain.Bite{{TrapID: "key", At: now.Add(-time.Hour), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.1"}}
	v := buildMap(traps, bites, now, now.Add(-24*time.Hour))

	if len(v.Lanes) != 4 || v.Planted != 6 || v.Touched != 2 {
		t.Fatalf("lanes=%d planted=%d touched=%d", len(v.Lanes), v.Planted, v.Touched)
	}
	state := map[string]string{}
	for _, l := range v.Lanes {
		for _, g := range l.Groups {
			for _, n := range g.Nodes {
				state[n.Trap.ID] = n.State
				if n.Y+n.H > v.H || n.X < l.X || n.X+n.W > l.X+laneW {
					t.Errorf("node %s lies outside its lane or the drawing", n.Trap.ID)
				}
			}
		}
	}
	want := map[string]string{"tool": "quiet", "key": "hot", "old-key": "bitten", "notice": "quiet", "link": "quiet", "maze": "off"}
	for id, s := range want {
		if state[id] != s {
			t.Errorf("%s: state %q, want %q", id, state[id], s)
		}
	}
	// Named places come before the unplaced group.
	cfg := v.Lanes[1]
	if len(cfg.Groups) != 2 || cfg.Groups[0].Label != "deploy repo" || cfg.Groups[1].Label != "No location set" {
		t.Fatalf("config lane groups: %+v", cfg.Groups)
	}
	if len(v.Paths) != 0 {
		t.Fatal("one trap touched by one visitor is not a route")
	}
}

func TestBuildMapTracesVisitorsInOrder(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	traps := []domain.TrapSummary{
		summary("tool", domain.KindHoneyTool, "agent", 1, now),
		summary("key", domain.KindHoneyRecord, "repo", 2, now),
		summary("notice", domain.KindInstruction, "repo", 1, now),
		summary("maze", domain.KindMaze, "edge", 4, now),
	}
	at := func(min int) time.Time { return now.Add(time.Duration(min-60) * time.Minute) }
	bites := []domain.Bite{ // deliberately out of order
		{TrapID: "maze", At: at(9), Channel: domain.ChannelMaze, SourceIP: "203.0.113.7", Client: "python"},
		{TrapID: "notice", At: at(1), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
		{TrapID: "key", At: at(4), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
		{TrapID: "key", At: at(5), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
		{TrapID: "notice", At: at(8), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
		{TrapID: "tool", At: at(3), Channel: domain.ChannelTool, Session: "s-1"},
		{TrapID: "key", At: at(2), Channel: domain.ChannelHTTP, SourceIP: "198.51.100.9"},
		{TrapID: "gone", At: at(6), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
		{TrapID: "maze", At: now.Add(-48 * time.Hour), Channel: domain.ChannelMaze, SourceIP: "198.51.100.9"},
	}
	v := buildMap(traps, bites, now, now.Add(-24*time.Hour))
	if len(v.Visitors) != 1 {
		t.Fatalf("visitors = %+v, want only the one that touched several traps", v.Visitors)
	}
	vis := v.Visitors[0]
	if got := strings.Join(vis.Steps, ">"); got != "notice>key>maze" {
		t.Fatalf("route = %s, want notice>key>maze (first touch of each, in time order)", got)
	}
	if vis.Source != "203.0.113.7" || vis.Client != "python" || vis.Bites != 5 || !vis.First.Equal(at(1)) || !vis.Last.Equal(at(9)) {
		t.Fatalf("visitor = %+v", vis)
	}
	p := v.Paths[0]
	if len(p.Markers) != 3 || p.Markers[0].N != 1 || p.Markers[2].N != 3 || strings.Count(p.D, "M") != 2 {
		t.Fatalf("path = %+v", p)
	}
}

func TestBuildMapDrawsOnlyTheNewestRoutes(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	traps := []domain.TrapSummary{summary("a", domain.KindHoneyRecord, "", 9, now), summary("b", domain.KindMaze, "", 9, now)}
	var bites []domain.Bite
	for i := 0; i < len(pathColors)+2; i++ {
		ip := "203.0.113." + string(rune('1'+i))
		bites = append(bites,
			domain.Bite{TrapID: "a", At: now.Add(time.Duration(i-100) * time.Minute), Channel: domain.ChannelHTTP, SourceIP: ip},
			domain.Bite{TrapID: "b", At: now.Add(time.Duration(i-99) * time.Minute), Channel: domain.ChannelMaze, SourceIP: ip})
	}
	v := buildMap(traps, bites, now, now.Add(-24*time.Hour))
	if len(v.Visitors) != len(pathColors) || v.More != 2 {
		t.Fatalf("drawn %d, more %d", len(v.Visitors), v.More)
	}
	if v.Visitors[0].Source != "203.0.113.8" {
		t.Fatalf("the newest route should come first, got %s", v.Visitors[0].Source)
	}
}

func TestMapPage(t *testing.T) {
	s := newSite(t)
	s.login()
	if _, body := s.get("/map"); !strings.Contains(body, "Nothing is planted yet") {
		t.Fatalf("empty map: %s", body)
	}
	s.post("/traps", url.Values{"kind": {"honey-record"}, "name": {"ledger <key>"}, "location": {"deploy repo"}})
	s.post("/traps", url.Values{"kind": {"maze"}, "name": {"old backups"}, "location": {"edge"}})
	ctx := context.Background()
	pid := mustProject(t, s)
	traps, _ := s.svc.Store.ListTraps(ctx, pid)
	for i, tr := range traps {
		s.svc.Store.RecordBite(ctx, domain.Bite{ID: domain.NewID("bit"), TrapID: tr.ID, ProjectID: pid, At: s.now.Add(time.Duration(i-10) * time.Minute),
			Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7", Client: "curl"}, nil)
	}
	code, body := s.get("/map")
	for _, want := range []string{"deploy repo", "ledger &lt;key&gt;", "old backups", "203.0.113.7", "2 traps planted, 2 touched", `stroke="#62c4b3"`, `class="hot"`, "→", `aria-current="page"`} {
		if !strings.Contains(body, want) {
			t.Errorf("map page (%d) lacks %q", code, want)
		}
	}
	if strings.Contains(body, "ZgotmplZ") {
		t.Error("the template engine refused a value on the map page")
	}
	if _, body := s.get("/map?window=nonsense"); !strings.Contains(body, "in the last 7d") {
		t.Error("an unknown window should fall back to 7 days")
	}
}
