package ui

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

var mapNow = time.Unix(1_700_000_000, 0).UTC()

func summary(id string, kind domain.Kind, loc string, bites int, at time.Time) domain.TrapSummary {
	return domain.TrapSummary{Trap: domain.Trap{ID: id, Kind: kind, Name: id, Location: loc, CreatedAt: at}, Bites: bites}
}

func day() mapOptions { return mapOptions{Since: mapNow.Add(-24 * time.Hour)} }

func cards(v mapView) map[string]*mapNode {
	out := map[string]*mapNode{}
	for _, l := range v.Lanes {
		for _, g := range l.Groups {
			for _, n := range g.Nodes {
				out[n.Label] = n
			}
		}
	}
	return out
}

func TestBuildMapLayoutAndStates(t *testing.T) {
	off := mapNow
	traps := []domain.TrapSummary{
		summary("tool", domain.KindHoneyTool, "support agent", 0, mapNow),
		summary("key", domain.KindHoneyRecord, "deploy repo", 3, mapNow),
		summary("old-key", domain.KindHoneyRecord, "", 1, mapNow),
		summary("notice", domain.KindInstruction, "deploy repo", 0, mapNow.Add(time.Second)),
		summary("link", domain.KindHiddenLink, "Deploy repo", 0, mapNow),
		summary("maze", domain.KindMaze, "edge", 0, mapNow),
	}
	traps[5].DisabledAt = &off
	bites := []domain.Bite{{TrapID: "key", At: mapNow.Add(-time.Hour), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.1"}}
	v := buildMap(traps, bites, day())

	if len(v.Lanes) != 4 || v.Planted != 6 || v.Touched != 2 {
		t.Fatalf("lanes=%d planted=%d touched=%d", len(v.Lanes), v.Planted, v.Touched)
	}
	got := cards(v)
	want := map[string]string{"tool": "quiet", "key": "hot", "old-key": "bitten", "notice": "quiet", "link": "quiet", "maze": "off"}
	for id, s := range want {
		if got[id] == nil || got[id].State != s {
			t.Errorf("%s: card %+v, want state %q", id, got[id], s)
		}
	}
	for _, l := range v.Lanes {
		for _, g := range l.Groups {
			for _, n := range g.Nodes {
				if n.Y+n.H > v.H || n.X < l.X || n.X+n.W > l.X+laneW {
					t.Errorf("card %s lies outside its lane or the drawing", n.Label)
				}
			}
		}
	}
	// Named places come before the unplaced group.
	cfg := v.Lanes[1]
	if len(cfg.Groups) != 2 || cfg.Groups[0].Label != "deploy repo" || cfg.Groups[1].Label != noPlace {
		t.Fatalf("config lane groups: %+v", cfg.Groups)
	}
	if got["key"].Href != "/traps/key" || !strings.Contains(got["maze"].Sub, "disabled") {
		t.Errorf("card links or labels wrong: %+v %+v", got["key"], got["maze"])
	}
	if len(v.Paths) != 0 {
		t.Fatal("one trap touched by one visitor is not a route")
	}
}

func TestBuildMapTracesVisitorsInOrder(t *testing.T) {
	traps := []domain.TrapSummary{
		summary("tool", domain.KindHoneyTool, "agent", 1, mapNow),
		summary("key", domain.KindHoneyRecord, "repo", 2, mapNow),
		summary("notice", domain.KindInstruction, "repo", 1, mapNow),
		summary("maze", domain.KindMaze, "edge", 4, mapNow),
	}
	at := func(min int) time.Time { return mapNow.Add(time.Duration(min-60) * time.Minute) }
	bites := []domain.Bite{ // deliberately out of order
		{TrapID: "maze", At: at(9), Channel: domain.ChannelMaze, SourceIP: "203.0.113.7", Client: "python"},
		{TrapID: "notice", At: at(1), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
		{TrapID: "key", At: at(4), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
		{TrapID: "key", At: at(5), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
		{TrapID: "notice", At: at(8), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
		{TrapID: "tool", At: at(3), Channel: domain.ChannelTool, Session: "s-1"},
		{TrapID: "key", At: at(2), Channel: domain.ChannelHTTP, SourceIP: "198.51.100.9"},
		{TrapID: "gone", At: at(6), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
		{TrapID: "maze", At: mapNow.Add(-48 * time.Hour), Channel: domain.ChannelMaze, SourceIP: "198.51.100.9"},
	}
	v := buildMap(traps, bites, day())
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
	if len(p.Markers) != 3 || p.Markers[0].N != 1 || p.Markers[2].N != 3 || strings.Count(p.D, "M") != 2 || p.Dim {
		t.Fatalf("path = %+v", p)
	}
}

func TestBuildMapDrawsOnlyTheNewestRoutesAndFocusesOne(t *testing.T) {
	traps := []domain.TrapSummary{summary("a", domain.KindHoneyRecord, "", 9, mapNow), summary("b", domain.KindMaze, "", 9, mapNow)}
	var bites []domain.Bite
	for i := 0; i < len(pathColors)+2; i++ {
		ip := fmt.Sprintf("203.0.113.%d", i+1)
		bites = append(bites,
			domain.Bite{TrapID: "a", At: mapNow.Add(time.Duration(i-100) * time.Minute), Channel: domain.ChannelHTTP, SourceIP: ip},
			domain.Bite{TrapID: "b", At: mapNow.Add(time.Duration(i-99) * time.Minute), Channel: domain.ChannelMaze, SourceIP: ip})
	}
	v := buildMap(traps, bites, day())
	if len(v.Visitors) != len(pathColors) || v.More != 2 {
		t.Fatalf("drawn %d, more %d", len(v.Visitors), v.More)
	}
	if v.Visitors[0].Source != "203.0.113.8" {
		t.Fatalf("the newest route should come first, got %s", v.Visitors[0].Source)
	}

	opt := day()
	opt.Focus = 2
	f := buildMap(traps, bites, opt)
	lit := 0
	for _, p := range f.Paths {
		if !p.Dim {
			lit++
		}
	}
	last := f.Paths[len(f.Paths)-1]
	if lit != 1 || last.Dim || !last.Top || last.Color != pathColors[1] || !f.Visitors[1].Focus || f.Visitors[0].Focus {
		t.Fatalf("focus on route 2: %d lit, last drawn %+v", lit, last)
	}
	opt.Focus = 99
	if g := buildMap(traps, bites, opt); g.Paths[0].Dim {
		t.Fatal("a focus on a route that does not exist dimmed everything")
	}
}

// The drawing has a fixed budget. However much is planted and bitten, the map
// must stay about one screen tall and keep what was bitten in view.
func TestBuildMapStaysBoundedAtScale(t *testing.T) {
	var traps []domain.TrapSummary
	var bites []domain.Bite
	kinds := []domain.Kind{domain.KindHoneyTool, domain.KindHoneyRecord, domain.KindInstruction, domain.KindMaze}
	for i := 0; i < 2000; i++ {
		tr := summary(fmt.Sprintf("trap-%04d", i), kinds[i%4], fmt.Sprintf("place %03d", i%160), 0, mapNow.Add(time.Duration(i)*time.Second))
		if i%97 == 0 {
			tr.Bites = 3
			for j := 0; j < 3; j++ {
				bites = append(bites, domain.Bite{TrapID: tr.ID, At: mapNow.Add(-time.Duration(i+j) * time.Second), Channel: domain.ChannelHTTP, SourceIP: fmt.Sprintf("203.0.113.%d", i%9)})
			}
		}
		traps = append(traps, tr)
	}
	maxH := laneTop + mapPerLane*(nodeH+nodeGap) + 40
	for name, opt := range map[string]mapOptions{
		"by place":     {Since: mapNow.Add(-24 * time.Hour), ByPlace: true},
		"by trap":      {Since: mapNow.Add(-24 * time.Hour)},
		"touched only": {Since: mapNow.Add(-24 * time.Hour), ByPlace: true, TouchedOnly: true},
	} {
		v := buildMap(traps, bites, opt)
		if v.H > maxH {
			t.Errorf("%s: the map is %d tall, over the budget of %d", name, v.H, maxH)
		}
		hot := 0
		for _, l := range v.Lanes {
			n := 0
			for _, g := range l.Groups {
				for _, c := range g.Nodes {
					n++
					if c.State == "hot" {
						hot++
					}
					if c.Y+c.H > v.H {
						t.Errorf("%s: card %q runs off the drawing", name, c.Label)
					}
				}
			}
			if n > mapPerLane {
				t.Errorf("%s: lane %s shows %d cards, cap is %d", name, l.Title, n, mapPerLane)
			}
		}
		if hot == 0 {
			t.Errorf("%s: no bitten card is in view; the recently bitten must be shown first", name)
		}
		if len(v.Paths) > len(pathColors) {
			t.Errorf("%s: %d routes drawn", name, len(v.Paths))
		}
		for _, p := range v.Paths {
			for _, m := range p.Markers {
				if m.X < 0 || m.X > v.W || m.Y < 0 || m.Y > v.H {
					t.Errorf("%s: a route marker lies outside the drawing: %+v", name, m)
				}
			}
		}
		if v.Planted != 2000 || v.Touched != 21 {
			t.Errorf("%s: planted=%d touched=%d: the totals must count everything, not only what is drawn", name, v.Planted, v.Touched)
		}
	}
}

func TestBuildMapByPlaceAndMore(t *testing.T) {
	var traps []domain.TrapSummary
	for i := 0; i < 5; i++ {
		traps = append(traps, summary(fmt.Sprintf("r%d", i), domain.KindHoneyRecord, "deploy repo", i%2, mapNow))
	}
	traps = append(traps, summary("m", domain.KindMaze, "edge", 1, mapNow))
	bites := []domain.Bite{
		{TrapID: "r1", At: mapNow.Add(-3 * time.Minute), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
		{TrapID: "r3", At: mapNow.Add(-2 * time.Minute), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
		{TrapID: "m", At: mapNow.Add(-time.Minute), Channel: domain.ChannelMaze, SourceIP: "203.0.113.7"},
	}
	opt := day()
	opt.ByPlace = true
	v := buildMap(traps, bites, opt)
	c := cards(v)["deploy repo"]
	if c == nil || c.Sub != "5 traps · 2 touched" || c.Count != 2 || c.State != "hot" || c.Href != "/traps?place=deploy+repo" {
		t.Fatalf("place card = %+v", c)
	}
	// Two traps in one place are one card, so the route has two stops, not
	// three, while the table still names every trap.
	if len(v.Paths) != 1 || len(v.Paths[0].Markers) != 2 || strings.Join(v.Visitors[0].Steps, ">") != "r1>r3>m" {
		t.Fatalf("path = %+v, steps = %v", v.Paths, v.Visitors[0].Steps)
	}

	// Past the cap, the overflow folds into one card and a route into it
	// still has somewhere to land.
	var many []domain.TrapSummary
	for i := 0; i < 30; i++ {
		many = append(many, summary(fmt.Sprintf("k%02d", i), domain.KindHoneyRecord, fmt.Sprintf("p%02d", i), 0, mapNow))
	}
	many[29].Bites = 1
	many = append(many, summary("m", domain.KindMaze, "edge", 1, mapNow))
	old := []domain.Bite{
		{TrapID: "k29", At: mapNow.Add(-40 * 24 * time.Hour), Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7"},
	}
	w := buildMap(many, old, day())
	more := cards(w)["+ 19 more traps"]
	if more == nil || more.State != "more" {
		t.Fatalf("no overflow card: %v", cards(w))
	}
	if cards(w)["k29"] == nil {
		t.Fatal("a touched trap was folded away while quiet ones were shown")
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
	for _, want := range []string{"deploy repo", "ledger &lt;key&gt;", "old backups", "203.0.113.7", "2 traps planted, 2 touched", `stroke="#62c4b3"`, `class="route"`, `class="hot"`, ">Agent<", "→", `aria-current="page"`, `href="/map?route=1"`} {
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

	// Options keep each other's settings, and a place card links to its traps.
	_, body = s.get("/map?window=24h&view=places&show=touched&route=1")
	if strings.Index(body, `class="route top"`) < strings.LastIndex(body, "<rect x=") {
		t.Error("the highlighted route must be drawn after the cards, so it lies on top of them")
	}
	for _, want := range []string{`href="/map?show=touched&amp;view=places&amp;window=30d"`, `href="/map?view=places&amp;window=24h"`, "Show all routes", "Highlighted", `href="/traps?place=deploy&#43;repo"`, "1 trap · 1 touched"} {
		if !strings.Contains(body, want) {
			t.Errorf("map with options lacks %q", want)
		}
	}
	_, list := s.get("/traps?place=deploy+repo")
	if !strings.Contains(list, "ledger &lt;key&gt;") || strings.Contains(list, ">old backups</a>") || !strings.Contains(list, "Planted at: deploy repo") {
		t.Error("the trap list did not filter by place")
	}
	if !strings.Contains(list, `href="/traps?place=deploy&#43;repo&amp;show=touched"`) {
		t.Error("the state filters lose the place")
	}
	if _, both := s.get("/traps?place=deploy+repo&show=quiet"); strings.Contains(both, "ledger &lt;key&gt;") || !strings.Contains(both, "No traps match") {
		t.Error("place and state filters do not combine")
	}
}

// A window with more bites than the map reads says so instead of quietly
// drawing part of the picture.
func TestMapPageSaysWhenItIsTruncated(t *testing.T) {
	if testing.Short() {
		t.Skip("writes several thousand rows")
	}
	s := newSite(t)
	s.login()
	s.post("/traps", url.Values{"kind": {"maze"}, "name": {"busy"}})
	ctx := context.Background()
	pid := mustProject(t, s)
	traps, _ := s.svc.Store.ListTraps(ctx, pid)
	for i := 0; i < mapBites; i++ {
		s.svc.Store.RecordBite(ctx, domain.Bite{ID: fmt.Sprintf("bit_%d", i), TrapID: traps[0].ID, ProjectID: pid, At: s.now.Add(-time.Duration(i) * time.Second), Channel: domain.ChannelMaze}, nil)
	}
	if _, body := s.get("/map"); !strings.Contains(body, "newest 5,000") {
		t.Error("a truncated window is not flagged")
	}
	if _, body := s.get("/map?window=24h"); !strings.Contains(body, "newest 5,000") {
		t.Error("5,000 bites inside a day should still be flagged")
	}
}
