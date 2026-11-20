package ui

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
)

// The map draws the customer's own environment: where bait is planted, what
// has been touched, and the route each visitor took through the traps. It is
// plain server-rendered SVG, so it needs no script.

const (
	mapW      = 1080
	laneW     = 255
	laneGap   = 20
	laneTop   = 64
	nodeH     = 54
	nodeGap   = 12
	groupHead = 26
	groupGap  = 14
	nodePad   = 12
)

// lanes are the places a trap can live, left to right from the agent outwards.
var lanes = []struct {
	title string
	kinds []domain.Kind
}{
	{"Agent tools", []domain.Kind{domain.KindHoneyTool}},
	{"Config and data", []domain.Kind{domain.KindHoneyRecord}},
	{"Documents and pages", []domain.Kind{domain.KindInstruction, domain.KindHiddenLink}},
	{"Network", []domain.Kind{domain.KindDNS, domain.KindMaze}},
}

var pathColors = []string{"#62c4b3", "#c58af9", "#ff8a65", "#7fb2ff", "#e5d15a", "#f48fb1"}

type mapNode struct {
	Trap       domain.TrapSummary
	X, Y, W, H int
	Label      string
	State      string // quiet, bitten, hot or off
	Title      string
}

type mapGroup struct {
	Label string
	Y     int
	Nodes []mapNode
}

type mapLane struct {
	Title  string
	X      int
	Groups []mapGroup
	Empty  bool
}

type mapMarker struct {
	X, Y int
	N    int
}

type mapPath struct {
	Color   string
	D       string
	Markers []mapMarker
}

type mapVisitor struct {
	Color  string
	Source string
	Client string
	Bites  int
	First  time.Time
	Last   time.Time
	Steps  []string
}

type mapView struct {
	W, H     int
	Lanes    []mapLane
	Paths    []mapPath
	Visitors []mapVisitor
	More     int // visitors with a route that are not drawn
	Window   string
	Windows  []string
	Planted  int
	Touched  int
}

var mapWindows = map[string]time.Duration{"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}

func clipLabel(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// visitorKey says which bites belong to one visitor. A tool call has no
// network address of its own, so its agent session stands in.
func visitorKey(b domain.Bite) (key, label string) {
	if b.Channel == domain.ChannelTool {
		if b.Session == "" {
			return "", ""
		}
		return "session:" + b.Session, "session " + b.Session
	}
	if b.SourceIP == "" {
		return "", ""
	}
	if b.Channel == domain.ChannelDNS {
		// A DNS bite shows the resolver. It joins a route only when the
		// same address also made a web request.
		return "ip:" + b.SourceIP, b.SourceIP
	}
	return "ip:" + b.SourceIP, b.SourceIP
}

// buildMap lays out the traps and traces the visitors. bites may be in any
// order; only those at or after since count as recent.
func buildMap(traps []domain.TrapSummary, bites []domain.Bite, now, since time.Time) mapView {
	v := mapView{W: mapW}
	pos := map[string]*mapNode{}
	recent := map[string]int{}
	for _, b := range bites {
		if !b.At.Before(since) {
			recent[b.TrapID]++
		}
	}

	bottom := laneTop
	for i, l := range lanes {
		lane := mapLane{Title: l.title, X: i * (laneW + laneGap)}
		byLoc := map[string][]domain.TrapSummary{}
		for _, t := range traps {
			for _, k := range l.kinds {
				if t.Kind == k {
					loc := strings.TrimSpace(t.Location)
					if loc == "" {
						loc = "No location set"
					}
					byLoc[loc] = append(byLoc[loc], t)
				}
			}
		}
		locs := make([]string, 0, len(byLoc))
		for loc := range byLoc {
			locs = append(locs, loc)
		}
		sort.Slice(locs, func(a, b int) bool {
			// Unplaced traps go last so the named places read first.
			if (locs[a] == "No location set") != (locs[b] == "No location set") {
				return locs[b] == "No location set"
			}
			return strings.ToLower(locs[a]) < strings.ToLower(locs[b])
		})
		y := laneTop
		for _, loc := range locs {
			g := mapGroup{Label: clipLabel(loc, 30), Y: y}
			y += groupHead
			list := byLoc[loc]
			sort.Slice(list, func(a, b int) bool { return list[a].CreatedAt.Before(list[b].CreatedAt) })
			for _, t := range list {
				n := mapNode{Trap: t, X: lane.X + nodePad, Y: y, W: laneW - 2*nodePad, H: nodeH, Label: clipLabel(t.Name, 26), State: "quiet"}
				switch {
				case t.DisabledAt != nil:
					n.State = "off"
				case recent[t.ID] > 0:
					n.State = "hot"
				case t.Bites > 0:
					n.State = "bitten"
				}
				n.Title = fmt.Sprintf("%s (%s), %d bites", t.Name, t.Kind, t.Bites)
				g.Nodes = append(g.Nodes, n)
				y += nodeH + nodeGap
				v.Planted++
				if t.Bites > 0 {
					v.Touched++
				}
			}
			y += groupGap
			lane.Groups = append(lane.Groups, g)
		}
		lane.Empty = len(lane.Groups) == 0
		if y > bottom {
			bottom = y
		}
		v.Lanes = append(v.Lanes, lane)
	}
	for li := range v.Lanes {
		for gi := range v.Lanes[li].Groups {
			for ni := range v.Lanes[li].Groups[gi].Nodes {
				n := &v.Lanes[li].Groups[gi].Nodes[ni]
				pos[n.Trap.ID] = n
			}
		}
	}
	v.H = bottom + 16
	if v.H < laneTop+140 {
		v.H = laneTop + 140
	}

	// Trace each visitor: the distinct traps it touched, in the order it
	// first touched them. One trap alone is no route; the node shows it.
	type trail struct {
		key, label, client string
		first, last        time.Time
		bites              int
		order              []string
		seen               map[string]bool
	}
	sorted := append([]domain.Bite(nil), bites...)
	sort.SliceStable(sorted, func(a, b int) bool { return sorted[a].At.Before(sorted[b].At) })
	trails := map[string]*trail{}
	for _, b := range sorted {
		if b.At.Before(since) || pos[b.TrapID] == nil {
			continue
		}
		key, label := visitorKey(b)
		if key == "" {
			continue
		}
		tr := trails[key]
		if tr == nil {
			tr = &trail{key: key, label: label, first: b.At, seen: map[string]bool{}}
			trails[key] = tr
		}
		tr.last = b.At
		tr.bites++
		if tr.client == "" && b.Client != "" && b.Client != "none" {
			tr.client = b.Client
		}
		if !tr.seen[b.TrapID] {
			tr.seen[b.TrapID] = true
			tr.order = append(tr.order, b.TrapID)
		}
	}
	var routes []*trail
	for _, tr := range trails {
		if len(tr.order) >= 2 {
			routes = append(routes, tr)
		}
	}
	sort.Slice(routes, func(a, b int) bool {
		if !routes[a].last.Equal(routes[b].last) {
			return routes[a].last.After(routes[b].last)
		}
		return routes[a].key < routes[b].key
	})
	if len(routes) > len(pathColors) {
		v.More = len(routes) - len(pathColors)
		routes = routes[:len(pathColors)]
	}
	for i, tr := range routes {
		color := pathColors[i]
		p := mapPath{Color: color}
		vis := mapVisitor{Color: color, Source: tr.label, Client: tr.client, Bites: tr.bites, First: tr.first, Last: tr.last}
		// Each route is nudged a few pixels so two that share a hop stay
		// tellable apart.
		shift := (i - len(routes)/2) * 5
		var d strings.Builder
		for s, id := range tr.order {
			n := pos[id]
			vis.Steps = append(vis.Steps, n.Trap.Name)
			cy := n.Y + n.H/2 + shift
			if s == 0 {
				p.Markers = append(p.Markers, mapMarker{X: n.X + n.W, Y: cy, N: 1})
				continue
			}
			prev := pos[tr.order[s-1]]
			py := prev.Y + prev.H/2 + shift
			switch {
			case n.X > prev.X: // onward to a lane on the right
				x1, x2 := prev.X+prev.W, n.X
				fmt.Fprintf(&d, "M%d %d C%d %d %d %d %d %d ", x1, py, x1+40, py, x2-40, cy, x2, cy)
				p.Markers = append(p.Markers, mapMarker{X: x2, Y: cy, N: s + 1})
			case n.X < prev.X: // back to a lane on the left
				x1, x2 := prev.X, n.X+n.W
				fmt.Fprintf(&d, "M%d %d C%d %d %d %d %d %d ", x1, py, x1-40, py, x2+40, cy, x2, cy)
				p.Markers = append(p.Markers, mapMarker{X: x2, Y: cy, N: s + 1})
			default: // same lane: loop out to the right and back
				x := prev.X + prev.W
				fmt.Fprintf(&d, "M%d %d C%d %d %d %d %d %d ", x, py, x+34, py, x+34, cy, x, cy)
				p.Markers = append(p.Markers, mapMarker{X: x, Y: cy, N: s + 1})
			}
		}
		p.D = strings.TrimSpace(d.String())
		v.Paths = append(v.Paths, p)
		v.Visitors = append(v.Visitors, vis)
	}
	return v
}

func (u *UI) mapPage(w http.ResponseWriter, r *http.Request, p domain.Project) {
	window := r.URL.Query().Get("window")
	span, ok := mapWindows[window]
	if !ok {
		window, span = "7d", mapWindows["7d"]
	}
	traps, err := u.Service.Store.ListTraps(r.Context(), p.ID)
	if err != nil {
		u.fail(w, err)
		return
	}
	bites, err := u.Service.Store.ListBites(r.Context(), p.ID, store.BiteFilter{Limit: 1000})
	if err != nil {
		u.fail(w, err)
		return
	}
	now := u.Service.Now()
	view := buildMap(traps, bites, now, now.Add(-span))
	view.Window = window
	view.Windows = []string{"24h", "7d", "30d"}
	u.render(w, r, "map", 200, page{Project: &p, Section: "map", Map: &view})
}
