package ui

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
)

// The map draws the customer's own environment: where bait is planted, what
// has been touched, and the route each visitor took through the traps. It is
// plain server-rendered SVG, so it needs no script.
//
// It has to stay readable with five traps and with five thousand, so the
// drawing has a fixed budget. Past a couple of dozen traps a card stands for
// a place instead of a trap; each lane shows at most a dozen cards, the
// recently bitten ones first; and whatever does not fit folds into one
// "more" card that routes can still point at.

const (
	mapW       = 1080
	laneW      = 255
	laneGap    = 20
	laneTop    = 64
	nodeH      = 54
	nodeGap    = 12
	groupHead  = 26
	groupGap   = 14
	nodePad    = 12
	mapPerLane = 12   // cards per lane before the rest fold into "more"
	mapByPlace = 24   // traps above which cards stand for places
	mapBites   = 5000 // bites read for one window
	noPlace    = "No location set"
)

// lanes are the places a trap can live, left to right from the agent outwards.
var lanes = []struct {
	title string
	kinds []domain.Kind
}{
	{"Agent", []domain.Kind{domain.KindHoneyTool, domain.KindHoneyResource, domain.KindCanary}},
	{"Config and data", []domain.Kind{domain.KindHoneyRecord, domain.KindLogin}},
	{"Documents and pages", []domain.Kind{domain.KindInstruction, domain.KindHiddenLink, domain.KindBeacon}},
	{"Network", []domain.Kind{domain.KindDNS, domain.KindMaze}},
}

var pathColors = []string{"#62c4b3", "#c58af9", "#ff8a65", "#7fb2ff", "#e5d15a", "#f48fb1"}

// mapNode is one card: a trap, a place holding several traps, or the "more"
// card at the foot of a lane.
type mapNode struct {
	X, Y, W, H int
	Label      string
	Sub        string
	Count      int
	State      string // quiet, bitten, hot, off or more
	Title      string
	Href       string

	traps  []string
	recent int
	place  string
}

type mapGroup struct {
	Label string
	X, Y  int
	Nodes []*mapNode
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
	Dim     bool
	// Top marks the highlighted route, which is drawn over the cards.
	Top bool
}

type mapVisitor struct {
	N      int
	Color  string
	Source string
	Client string
	Bites  int
	First  time.Time
	Last   time.Time
	Steps  []string
	Href   string
	Focus  bool
}

type chipLink struct {
	Label string
	Href  string
	On    bool
	N     int
}

type mapView struct {
	W, H      int
	Lanes     []mapLane
	Paths     []mapPath
	Visitors  []mapVisitor
	More      int // visitors with a route that are not drawn
	Window    string
	Planted   int
	Touched   int
	ByPlace   bool
	Truncated bool

	WindowChips []chipLink
	ShowChips   []chipLink
	ViewChips   []chipLink
	ClearFocus  string
}

type mapOptions struct {
	Since       time.Time
	ByPlace     bool
	TouchedOnly bool
	Focus       int // 1-based route to highlight; 0 for none
}

var mapWindows = map[string]time.Duration{"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}

func clipLabel(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func placeOf(t domain.TrapSummary) string {
	if loc := strings.TrimSpace(t.Location); loc != "" {
		return loc
	}
	return noPlace
}

// visitorKey says which bites belong to one visitor. A tool call has no
// network address of its own, so its agent session stands in.
func visitorKey(b domain.Bite) (key, label string) {
	if b.Channel == domain.ChannelTool || b.Channel == domain.ChannelLeak {
		if b.Session == "" {
			return "", ""
		}
		return "session:" + b.Session, "session " + b.Session
	}
	if b.SourceIP == "" {
		return "", ""
	}
	return "ip:" + b.SourceIP, b.SourceIP
}

// laneCards turns one lane's traps into cards: one per trap, or one per place.
func laneCards(traps []domain.TrapSummary, recent map[string]int, byPlace bool) []*mapNode {
	if !byPlace {
		out := make([]*mapNode, 0, len(traps))
		for _, t := range traps {
			n := &mapNode{Label: clipLabel(t.Name, 26), Sub: string(t.Kind), Count: t.Bites, State: "quiet",
				Href: "/traps/" + t.ID, Title: fmt.Sprintf("%s (%s), %s", t.Name, t.Kind, plural(t.Bites, "bite", "bites")),
				traps: []string{t.ID}, recent: recent[t.ID], place: placeOf(t)}
			switch {
			case t.DisabledAt != nil:
				n.State, n.Sub = "off", n.Sub+" · disabled"
			case recent[t.ID] > 0:
				n.State = "hot"
			case t.Bites > 0:
				n.State = "bitten"
			}
			out = append(out, n)
		}
		return out
	}
	byLoc := map[string]*mapNode{}
	var order []string
	live, touched := map[string]int{}, map[string]int{}
	for _, t := range traps {
		loc := placeOf(t)
		n := byLoc[loc]
		if n == nil {
			n = &mapNode{Label: clipLabel(loc, 26), Href: "/traps?place=" + url.QueryEscape(loc), place: loc}
			byLoc[loc] = n
			order = append(order, loc)
		}
		n.traps = append(n.traps, t.ID)
		n.Count += t.Bites
		n.recent += recent[t.ID]
		if t.DisabledAt == nil {
			live[loc]++
		}
		if t.Bites > 0 {
			touched[loc]++
		}
	}
	out := make([]*mapNode, 0, len(order))
	for _, loc := range order {
		n := byLoc[loc]
		n.Sub = plural(len(n.traps), "trap", "traps")
		if touched[loc] > 0 {
			n.Sub += fmt.Sprintf(" · %d touched", touched[loc])
		}
		n.Title = fmt.Sprintf("%s: %s, %s", loc, n.Sub, plural(n.Count, "bite", "bites"))
		switch {
		case live[loc] == 0:
			n.State = "off"
		case n.recent > 0:
			n.State = "hot"
		case n.Count > 0:
			n.State = "bitten"
		default:
			n.State = "quiet"
		}
		out = append(out, n)
	}
	return out
}

// buildMap lays out the traps and traces the visitors. bites may be in any
// order; only those at or after opt.Since count as recent.
func buildMap(traps []domain.TrapSummary, bites []domain.Bite, opt mapOptions) mapView {
	v := mapView{W: mapW, ByPlace: opt.ByPlace}
	recent := map[string]int{}
	for _, b := range bites {
		if !b.At.Before(opt.Since) {
			recent[b.TrapID]++
		}
	}
	for _, t := range traps {
		v.Planted++
		if t.Bites > 0 {
			v.Touched++
		}
	}

	pos := map[string]*mapNode{}
	bottom := laneTop
	for i, l := range lanes {
		lane := mapLane{Title: l.title, X: i * (laneW + laneGap)}
		var mine []domain.TrapSummary
		for _, t := range traps {
			for _, k := range l.kinds {
				if t.Kind == k && (!opt.TouchedOnly || t.Bites > 0) {
					mine = append(mine, t)
				}
			}
		}
		sort.SliceStable(mine, func(a, b int) bool { return mine[a].CreatedAt.Before(mine[b].CreatedAt) })
		cards := laneCards(mine, recent, opt.ByPlace)

		// A lane that fits keeps a steady alphabetical order, so cards do
		// not jump about as bites arrive. One that does not fit puts the
		// recently bitten first, because those must not be the ones hidden.
		byName := func(a, b *mapNode) bool {
			if (a.place == noPlace) != (b.place == noPlace) {
				return b.place == noPlace
			}
			if pa, pb := strings.ToLower(a.place), strings.ToLower(b.place); pa != pb {
				return pa < pb
			}
			return false
		}
		if len(cards) <= mapPerLane {
			sort.SliceStable(cards, func(a, b int) bool { return byName(cards[a], cards[b]) })
		} else {
			sort.SliceStable(cards, func(a, b int) bool {
				if cards[a].recent != cards[b].recent {
					return cards[a].recent > cards[b].recent
				}
				if cards[a].Count != cards[b].Count {
					return cards[a].Count > cards[b].Count
				}
				return byName(cards[a], cards[b])
			})
		}
		var hidden []*mapNode
		if len(cards) > mapPerLane {
			cards, hidden = cards[:mapPerLane-1], cards[mapPerLane-1:]
		}

		y := laneTop
		place := func(n *mapNode) {
			n.X, n.Y, n.W, n.H = lane.X+nodePad, y, laneW-2*nodePad, nodeH
			y += nodeH + nodeGap
			for _, id := range n.traps {
				pos[id] = n
			}
		}
		if opt.ByPlace || len(hidden) > 0 {
			// Cards carry their own place, or are sorted by activity:
			// either way a heading per place would say nothing.
			g := mapGroup{X: lane.X + nodePad, Y: y}
			for _, n := range cards {
				if !opt.ByPlace && n.place != noPlace {
					n.Sub = clipLabel(n.place, 16) + " · " + n.Sub
				}
				place(n)
				g.Nodes = append(g.Nodes, n)
			}
			if len(g.Nodes) > 0 {
				lane.Groups = append(lane.Groups, g)
			}
		} else {
			for start := 0; start < len(cards); {
				end := start
				for end < len(cards) && cards[end].place == cards[start].place {
					end++
				}
				g := mapGroup{Label: clipLabel(cards[start].place, 30), X: lane.X + nodePad + 2, Y: y}
				y += groupHead
				for _, n := range cards[start:end] {
					place(n)
					g.Nodes = append(g.Nodes, n)
				}
				y += groupGap
				lane.Groups = append(lane.Groups, g)
				start = end
			}
		}
		if len(hidden) > 0 {
			more := &mapNode{State: "more", Href: "/traps"}
			touched := 0
			for _, h := range hidden {
				more.traps = append(more.traps, h.traps...)
				more.Count += h.Count
				more.recent += h.recent
				if h.Count > 0 {
					touched++
				}
			}
			what := "traps"
			if opt.ByPlace {
				what = "places"
			}
			more.Label = fmt.Sprintf("+ %d more %s", len(hidden), what)
			more.Sub = "quiet"
			if touched > 0 {
				more.Sub = fmt.Sprintf("%d touched", touched)
				more.Href = "/traps?show=touched"
			}
			more.Title = more.Label + ", " + more.Sub
			place(more)
			lane.Groups = append(lane.Groups, mapGroup{X: lane.X + nodePad, Y: more.Y, Nodes: []*mapNode{more}})
		}
		lane.Empty = len(lane.Groups) == 0
		if y > bottom {
			bottom = y
		}
		v.Lanes = append(v.Lanes, lane)
	}
	v.H = bottom + 16
	if v.H < laneTop+140 {
		v.H = laneTop + 140
	}

	// Trace each visitor: the distinct traps it touched, in the order it
	// first touched them. One trap alone is no route; the card shows it.
	type trail struct {
		key, label, client string
		first, last        time.Time
		bites              int
		order              []string
		seen               map[string]bool
	}
	names := map[string]string{}
	for _, t := range traps {
		names[t.ID] = t.Name
	}
	sorted := append([]domain.Bite(nil), bites...)
	sort.SliceStable(sorted, func(a, b int) bool { return sorted[a].At.Before(sorted[b].At) })
	trails := map[string]*trail{}
	for _, b := range sorted {
		if b.At.Before(opt.Since) || names[b.TrapID] == "" {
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
	if opt.Focus > len(routes) {
		opt.Focus = 0
	}
	for i, tr := range routes {
		color := pathColors[i]
		p := mapPath{Color: color, Dim: opt.Focus != 0 && opt.Focus != i+1, Top: opt.Focus == i+1}
		vis := mapVisitor{N: i + 1, Color: color, Source: tr.label, Client: tr.client, Bites: tr.bites, First: tr.first, Last: tr.last, Focus: opt.Focus == i+1}
		// Each route is nudged a few pixels so two that share a hop stay
		// tellable apart.
		shift := (i - len(routes)/2) * 5
		var d strings.Builder
		var prev *mapNode
		step := 0
		for _, id := range tr.order {
			vis.Steps = append(vis.Steps, names[id])
			n := pos[id]
			if n == nil || n == prev {
				continue // filtered out of the drawing, or the same card again
			}
			step++
			cy := n.Y + n.H/2 + shift
			if prev == nil {
				p.Markers = append(p.Markers, mapMarker{X: n.X + n.W, Y: cy, N: step})
				prev = n
				continue
			}
			py := prev.Y + prev.H/2 + shift
			switch {
			case n.X > prev.X: // onward to a lane on the right
				x1, x2 := prev.X+prev.W, n.X
				fmt.Fprintf(&d, "M%d %d C%d %d %d %d %d %d ", x1, py, x1+40, py, x2-40, cy, x2, cy)
				p.Markers = append(p.Markers, mapMarker{X: x2, Y: cy, N: step})
			case n.X < prev.X: // back to a lane on the left
				x1, x2 := prev.X, n.X+n.W
				fmt.Fprintf(&d, "M%d %d C%d %d %d %d %d %d ", x1, py, x1-40, py, x2+40, cy, x2, cy)
				p.Markers = append(p.Markers, mapMarker{X: x2, Y: cy, N: step})
			default: // same lane: loop out to the right and back
				x := prev.X + prev.W
				fmt.Fprintf(&d, "M%d %d C%d %d %d %d %d %d ", x, py, x+34, py, x+34, cy, x, cy)
				p.Markers = append(p.Markers, mapMarker{X: x, Y: cy, N: step})
			}
			prev = n
		}
		p.D = strings.TrimSpace(d.String())
		v.Paths = append(v.Paths, p)
		v.Visitors = append(v.Visitors, vis)
	}
	// The focused route is drawn last, so it lies on top of the dimmed ones.
	if opt.Focus > 0 {
		f := v.Paths[opt.Focus-1]
		v.Paths = append(append(v.Paths[:opt.Focus-1:opt.Focus-1], v.Paths[opt.Focus:]...), f)
	}
	return v
}

func (u *UI) mapPage(w http.ResponseWriter, r *http.Request, p domain.Project) {
	q := r.URL.Query()
	window := q.Get("window")
	span, ok := mapWindows[window]
	if !ok {
		window, span = "7d", mapWindows["7d"]
	}
	traps, err := u.Service.Store.ListTraps(r.Context(), p.ID)
	if err != nil {
		u.fail(w, err)
		return
	}
	now := u.Service.Now()
	since := now.Add(-span)
	bites, err := u.Service.Store.ListBites(r.Context(), p.ID, store.BiteFilter{Since: since, Limit: mapBites})
	if err != nil {
		u.fail(w, err)
		return
	}
	view := q.Get("view")
	byPlace := view == "places" || (view != "traps" && len(traps) > mapByPlace)
	show := q.Get("show")
	focus := 0
	fmt.Sscanf(q.Get("route"), "%d", &focus)
	if focus < 0 {
		focus = 0
	}
	m := buildMap(traps, bites, mapOptions{Since: since, ByPlace: byPlace, TouchedOnly: show == "touched", Focus: focus})
	m.Window = window
	m.Truncated = len(bites) == mapBites

	// Every control keeps the others' settings.
	link := func(key, value string) string {
		next := url.Values{}
		for _, k := range []string{"window", "view", "show"} {
			if v := q.Get(k); v != "" {
				next.Set(k, v)
			}
		}
		if value == "" {
			next.Del(key)
		} else {
			next.Set(key, value)
		}
		if len(next) == 0 {
			return "/map"
		}
		return "/map?" + next.Encode()
	}
	for _, wname := range []string{"24h", "7d", "30d"} {
		m.WindowChips = append(m.WindowChips, chipLink{Label: "Last " + wname, Href: link("window", wname), On: wname == window})
	}
	m.ShowChips = []chipLink{
		{Label: "All traps", Href: link("show", ""), On: show != "touched"},
		{Label: "Touched only", Href: link("show", "touched"), On: show == "touched"},
	}
	m.ViewChips = []chipLink{
		{Label: "By place", Href: link("view", "places"), On: byPlace},
		{Label: "By trap", Href: link("view", "traps"), On: !byPlace},
	}
	for i := range m.Visitors {
		m.Visitors[i].Href = link("route", fmt.Sprint(m.Visitors[i].N))
	}
	if focus > 0 {
		m.ClearFocus = link("route", "")
	}
	u.render(w, r, "map", 200, page{Project: &p, Section: "map", Map: &m})
}
