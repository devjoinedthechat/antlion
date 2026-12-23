// Package ui is the dashboard. It is rendered on the server and embedded in
// the binary, so a self-hosted antlion needs nothing but the one file. It
// works without JavaScript; the one script adds copy buttons.
package ui

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/devjoinedthechat/antlion/internal/api"
	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

//go:embed templates/*.html
var templates embed.FS

//go:embed static
var static embed.FS

const (
	cookieName  = "antlion_session"
	flashCookie = "antlion_flash"
	sessionTTL  = 7 * 24 * time.Hour
)

// UI serves the dashboard.
type UI struct {
	Service *api.Service
	// CookieKey signs session cookies.
	CookieKey []byte

	pages map[string]*template.Template
	asset string
}

// New parses the templates.
func New(svc *api.Service, cookieKey []byte) *UI {
	u := &UI{Service: svc, CookieKey: cookieKey, pages: map[string]*template.Template{}}

	// The asset version is a hash of the static files, so a new build
	// changes their URLs and they can be cached for good.
	sum := sha256.New()
	fs.WalkDir(static, "static", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := static.ReadFile(path)
			sum.Write(data)
		}
		return nil
	})
	u.asset = hex.EncodeToString(sum.Sum(nil))[:10]

	funcs := template.FuncMap{
		"asset":    func() string { return u.asset },
		"icon":     icon,
		"kindIcon": kindIcon,
		"deref":    func(t *time.Time) time.Time { return *t },
		"add":      func(a, b int) int { return a + b },
		"what":     what,
		"detail":   detail,
		"agoShort": func(t time.Time) string { return agoShort(svc.Now().Sub(t)) },
		"when": func(t time.Time) template.HTML {
			return template.HTML(fmt.Sprintf(`<time datetime="%s" title="%s">%s</time>`,
				t.UTC().Format(time.RFC3339), t.UTC().Format("2 Jan 2006, 15:04:05 UTC"), html.EscapeString(ago(svc.Now().Sub(t)))))
		},
		"span": func(first, last time.Time) string {
			a, b := ago(svc.Now().Sub(first)), ago(svc.Now().Sub(last))
			if a == b {
				return a
			}
			return a + " to " + b
		},
		"trapState":      trapState,
		"trapStateLabel": func(t domain.TrapSummary) string { return stateLabels[trapState(t)] },
	}
	for _, page := range []string{"login", "index", "traps", "bites", "map", "trap_new", "trap", "sinks"} {
		u.pages[page] = template.Must(template.New("").Funcs(funcs).ParseFS(templates, "templates/base.html", "templates/"+page+".html"))
	}
	return u
}

func ago(d time.Duration) string {
	switch {
	case d < 5*time.Second:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// agoShort is ago for a headline number: "4m", "3h", "12d".
func agoShort(d time.Duration) string {
	switch {
	case d < 5*time.Second:
		return "Now"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// trapState is the one word the lists show for a trap.
func trapState(t domain.TrapSummary) string {
	switch {
	case t.DisabledAt != nil:
		return "disabled"
	case t.Bites > 0:
		return "touched"
	default:
		return "live"
	}
}

var stateLabels = map[string]string{"disabled": "Disabled", "touched": "Touched", "live": "Quiet"}

// what describes a bite in a few words for the table.
func what(b domain.Bite) string {
	switch b.Channel {
	case domain.ChannelTool:
		s := "Called " + b.Tool
		if b.Session != "" {
			s += " in session " + b.Session
		}
		return s
	case domain.ChannelDNS:
		return "Looked up " + b.DNSName + " (" + b.DNSType + ")"
	case domain.ChannelLeak:
		s := "Canary phrase seen"
		if where, _ := b.Detail["where"].(string); where != "" {
			s += " in " + where
		}
		if b.Session != "" {
			s += ", session " + b.Session
		}
		return s
	default:
		if attempt, _ := b.Detail["login_attempt"].(bool); attempt {
			user, _ := b.Detail["username"].(string)
			if used, _ := b.Detail["used_password"].(bool); used {
				return "Signed in as " + user + " with the planted password"
			}
			return "Tried to sign in as " + user
		}
		s := b.Method + " " + b.Path
		if used, _ := b.Detail["used_key"].(bool); used {
			s += " with the trap's fake key"
		}
		return s
	}
}

// detail is everything else recorded about a bite, as indented JSON, or ""
// when there is nothing more to show.
func detail(b domain.Bite) string {
	m := map[string]any{}
	for k, v := range b.Detail {
		m[k] = v
	}
	if b.UserAgent != "" {
		m["user_agent"] = b.UserAgent
	}
	if len(m) == 0 {
		return ""
	}
	// The template escapes this for HTML, so JSON's own escaping of < and >
	// would only make the request harder to read.
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return ""
	}
	return strings.TrimSpace(buf.String())
}

// Handler returns the dashboard routes.
func (u *UI) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", u.loginPage)
	mux.HandleFunc("POST /login", u.login)
	mux.HandleFunc("POST /logout", u.logout)
	mux.HandleFunc("GET /{$}", u.session(u.overview))
	mux.HandleFunc("GET /traps", u.session(u.traps))
	mux.HandleFunc("GET /traps/new", u.session(u.trapNew))
	mux.HandleFunc("POST /traps", u.session(u.trapCreate))
	mux.HandleFunc("GET /traps/{id}", u.session(u.trap))
	mux.HandleFunc("POST /traps/{id}/disable", u.session(u.trapDisable))
	mux.HandleFunc("GET /bites", u.session(u.bites))
	mux.HandleFunc("GET /map", u.session(u.mapPage))
	mux.HandleFunc("GET /sinks", u.session(u.sinks))
	mux.HandleFunc("POST /sinks", u.session(u.sinkCreate))
	mux.HandleFunc("POST /sinks/{id}/test", u.session(u.sinkTest))
	mux.HandleFunc("POST /sinks/{id}/delete", u.session(u.sinkDelete))

	files := http.FileServerFS(static)
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") == u.asset {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})

	// Every state change is a POST, and a POST from another site is refused
	// here before it can ride on the session cookie.
	guarded := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self' 'unsafe-inline'; script-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		guarded.ServeHTTP(w, r)
	})
}

// sign makes a session cookie value. The MAC covers the project's key hash
// too, so replacing the key (antlion key rotate) ends every session signed in
// with the old one, even on a server that is already running.
func (u *UI) sign(p domain.Project, exp int64) string {
	mac := hmac.New(sha256.New, u.CookieKey)
	fmt.Fprintf(mac, "%s.%d.%s", p.ID, exp, p.KeyHash)
	return fmt.Sprintf("%s.%d.%s", p.ID, exp, hex.EncodeToString(mac.Sum(nil)))
}

// verify returns the project a session cookie belongs to.
func (u *UI) verify(ctx context.Context, value string) (domain.Project, bool) {
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return domain.Project{}, false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || u.Service.Now().Unix() > exp {
		return domain.Project{}, false
	}
	p, err := u.Service.Store.ProjectByID(ctx, parts[0])
	if err != nil || !hmac.Equal([]byte(u.sign(p, exp)), []byte(value)) {
		return domain.Project{}, false
	}
	return p, true
}

type page struct {
	Project  *domain.Project
	Section  string
	Flash    string
	FlashErr bool

	Overview *overviewView
	Traps    []domain.TrapSummary
	Counts   map[string]int
	Filter   string
	Place    string
	Chips    []chipLink
	Bites    []biteRow

	Trap     domain.Trap
	Summary  domain.TrapSummary
	Artifact trap.Artifact

	Form      api.TrapInput
	Kinds     []kindInfo
	Presets   []string
	Styles    []string
	Resources []string

	Sinks []domain.Sink
	Map   *mapView
}

type biteRow struct {
	Bite     domain.Bite
	TrapName string
}

type dayBar struct {
	Label string
	N     int
	X, Y  int
	H     int
	Tick  bool
}

type overviewView struct {
	Planted  int
	Live     int
	Touched  int
	Bites24  int
	Total14  int
	LastBite *time.Time
	Days     []dayBar
	// Dropped is the touches the flood limit discarded since the server
	// started, across all traps.
	Dropped int64
}

func (u *UI) render(w http.ResponseWriter, r *http.Request, name string, code int, p page) {
	// A flash message travels in a short-lived cookie set by this server, so
	// a crafted link cannot put words on the page.
	if c, err := r.Cookie(flashCookie); err == nil && p.Flash == "" {
		if kind, msg, ok := strings.Cut(c.Value, ":"); ok {
			if text, err := url.QueryUnescape(msg); err == nil {
				p.Flash, p.FlashErr = text, kind == "e"
			}
		}
		http.SetCookie(w, &http.Cookie{Name: flashCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if err := u.pages[name].ExecuteTemplate(w, "base", p); err != nil {
		u.Service.Log.Error("render", "page", name, "err", err)
	}
}

func (u *UI) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	u.Service.Log.Error("ui", "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

type sessionHandler func(w http.ResponseWriter, r *http.Request, p domain.Project)

func (u *UI) session(next sessionHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(cookieName); err == nil {
			if p, ok := u.verify(r.Context(), c.Value); ok {
				next(w, r, p)
				return
			}
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}
}

func (u *UI) loginPage(w http.ResponseWriter, r *http.Request) {
	u.render(w, r, "login", 200, page{})
}

func (u *UI) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	key := strings.TrimSpace(r.PostFormValue("key"))
	p, err := u.Service.Store.ProjectByKeyHash(r.Context(), api.HashKey(key))
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			u.fail(w, err)
			return
		}
		u.render(w, r, "login", http.StatusUnauthorized, page{Flash: "That key is not known to this server.", FlashErr: true})
		return
	}
	exp := u.Service.Now().Add(sessionTTL)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: u.sign(p, exp.Unix()), Path: "/", Expires: exp,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (u *UI) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// rows loads bites with the names of their traps.
func (u *UI) rows(r *http.Request, p domain.Project, f store.BiteFilter) ([]biteRow, []domain.TrapSummary, error) {
	traps, err := u.Service.ListTraps(r.Context(), p.ID)
	if err != nil {
		return nil, nil, err
	}
	names := map[string]string{}
	for _, t := range traps {
		names[t.ID] = t.Name
	}
	bites, err := u.Service.Store.ListBites(r.Context(), p.ID, f)
	if err != nil {
		return nil, nil, err
	}
	rows := make([]biteRow, len(bites))
	for i, b := range bites {
		rows[i] = biteRow{Bite: b, TrapName: names[b.TrapID]}
	}
	return rows, traps, nil
}

const (
	chartDays   = 14
	chartW      = 1000
	chartBarW   = 44
	chartPitch  = 71
	chartBase   = 86
	chartHeight = 60
)

// buildOverview totals the traps and lays out the 14-day chart. perDay maps
// the start of each UTC day to its bite count.
func buildOverview(traps []domain.TrapSummary, perDay map[time.Time]int, bites24 int, now time.Time) *overviewView {
	o := &overviewView{Planted: len(traps), Bites24: bites24}
	for _, t := range traps {
		if t.DisabledAt == nil {
			o.Live++
		}
		if t.Bites > 0 {
			o.Touched++
		}
		o.Dropped += t.Dropped
		if t.LastBite != nil && (o.LastBite == nil || t.LastBite.After(*o.LastBite)) {
			last := *t.LastBite
			o.LastBite = &last
		}
	}
	today := now.UTC().Truncate(24 * time.Hour)
	max := 0
	for i := 0; i < chartDays; i++ {
		day := today.AddDate(0, 0, i-chartDays+1)
		n := perDay[day]
		if n > max {
			max = n
		}
		o.Total14 += n
		o.Days = append(o.Days, dayBar{Label: day.Format("2 Jan"), N: n, X: (chartW-chartDays*chartPitch)/2 + i*chartPitch + (chartPitch-chartBarW)/2, Tick: i%2 == 1})
	}
	for i := range o.Days {
		d := &o.Days[i]
		d.H = 2 // an empty day still shows a stub, so the axis reads as days
		if d.N > 0 {
			d.H = 6 + d.N*(chartHeight-6)/max
		}
		d.Y = chartBase - d.H
	}
	return o
}

func (u *UI) overview(w http.ResponseWriter, r *http.Request, p domain.Project) {
	rows, traps, err := u.rows(r, p, store.BiteFilter{Limit: 8})
	if err != nil {
		u.fail(w, err)
		return
	}
	now := u.Service.Now()
	since := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -chartDays+1)
	perDay, err := u.Service.Store.BiteHistogram(r.Context(), p.ID, since, 24*time.Hour)
	if err != nil {
		u.fail(w, err)
		return
	}
	perHour, err := u.Service.Store.BiteHistogram(r.Context(), p.ID, now.Add(-24*time.Hour), time.Hour)
	if err != nil {
		u.fail(w, err)
		return
	}
	bites24 := 0
	for _, n := range perHour {
		bites24 += n
	}
	u.render(w, r, "index", 200, page{Project: &p, Section: "overview", Overview: buildOverview(traps, perDay, bites24, now), Bites: rows})
}

func (u *UI) traps(w http.ResponseWriter, r *http.Request, p domain.Project) {
	all, err := u.Service.Store.ListTraps(r.Context(), p.ID)
	if err != nil {
		u.fail(w, err)
		return
	}
	filter := r.URL.Query().Get("show")
	want := map[string]string{"touched": "touched", "quiet": "live", "disabled": "disabled"}[filter]
	if want == "" {
		filter = "all"
	}
	// A place on the map links here to list what is planted there.
	place := strings.TrimSpace(r.URL.Query().Get("place"))
	if place != "" {
		kept := all[:0]
		for _, t := range all {
			if strings.EqualFold(placeOf(t), place) {
				kept = append(kept, t)
			}
		}
		all = kept
	}
	counts := map[string]int{"all": len(all), "touched": 0, "quiet": 0, "disabled": 0}
	var shown []domain.TrapSummary
	for _, t := range all {
		state := trapState(t)
		switch state {
		case "live":
			counts["quiet"]++
		default:
			counts[state]++
		}
		if want == "" || state == want {
			shown = append(shown, t)
		}
	}
	// Touched traps first: they are what someone opening this page wants.
	sort.SliceStable(shown, func(a, b int) bool {
		la, lb := shown[a].LastBite, shown[b].LastBite
		if (la == nil) != (lb == nil) {
			return la != nil
		}
		return la != nil && la.After(*lb)
	})
	// The state filters keep the place filter, and the other way round.
	var chips []chipLink
	for _, c := range []struct{ key, label string }{{"all", "All"}, {"touched", "Touched"}, {"quiet", "Quiet"}, {"disabled", "Disabled"}} {
		q := url.Values{}
		if c.key != "all" {
			q.Set("show", c.key)
		}
		if place != "" {
			q.Set("place", place)
		}
		href := "/traps"
		if len(q) > 0 {
			href += "?" + q.Encode()
		}
		chips = append(chips, chipLink{Label: c.label, Href: href, On: filter == c.key, N: counts[c.key]})
	}
	u.render(w, r, "traps", 200, page{Project: &p, Section: "traps", Traps: shown, Counts: counts, Filter: filter, Place: place, Chips: chips})
}

func (u *UI) bites(w http.ResponseWriter, r *http.Request, p domain.Project) {
	f := store.BiteFilter{Limit: 200}
	channel := r.URL.Query().Get("channel")
	switch domain.Channel(channel) {
	case domain.ChannelHTTP, domain.ChannelDNS, domain.ChannelTool, domain.ChannelMaze, domain.ChannelLeak:
		f.Channel = domain.Channel(channel)
	default:
		channel = ""
	}
	rows, _, err := u.rows(r, p, f)
	if err != nil {
		u.fail(w, err)
		return
	}
	u.render(w, r, "bites", 200, page{Project: &p, Section: "bites", Bites: rows, Filter: channel})
}

func (u *UI) newTrapPage(p *domain.Project, form api.TrapInput) page {
	if form.Kind == "" {
		form.Kind = domain.KindHoneyTool
	}
	return page{Project: p, Section: "traps", Form: form, Kinds: kindChoices(u.Service.Endpoints.Zone() != ""),
		Presets: trap.HoneyToolPresets(), Styles: trap.InstructionStyles(), Resources: trap.HoneyResourcePresets()}
}

func (u *UI) trapNew(w http.ResponseWriter, r *http.Request, p domain.Project) {
	u.render(w, r, "trap_new", 200, u.newTrapPage(&p, api.TrapInput{}))
}

// paramsFor are the form fields each kind reads.
var paramsFor = map[domain.Kind][]string{
	domain.KindHoneyTool:   {"preset", "naming"},
	domain.KindInstruction: {"style"},
	domain.KindHoneyRecord: {"service"},
	domain.KindHiddenLink:  {"label"},

	domain.KindHoneyResource: {"resource"},
	domain.KindCanary:        {"form"},
	domain.KindLogin:         {"title", "username"},
}

func (u *UI) trapCreate(w http.ResponseWriter, r *http.Request, p domain.Project) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	in := api.TrapInput{Kind: domain.Kind(r.PostFormValue("kind")), Name: r.PostFormValue("name"), Note: r.PostFormValue("note"),
		Location: r.PostFormValue("location"), Params: map[string]string{}}
	for _, field := range append([]string{trap.ParamBase, trap.ParamPath}, paramsFor[in.Kind]...) {
		if v := strings.TrimSpace(r.PostFormValue(field)); v != "" {
			in.Params[field] = v
		}
	}
	t, _, err := u.Service.CreateTrap(r.Context(), p.ID, in)
	var bad api.InputError
	if errors.As(err, &bad) {
		pg := u.newTrapPage(&p, in)
		pg.Flash, pg.FlashErr = bad.Error(), true
		u.render(w, r, "trap_new", http.StatusBadRequest, pg)
		return
	}
	if err != nil {
		u.fail(w, err)
		return
	}
	http.Redirect(w, r, "/traps/"+t.ID, http.StatusSeeOther)
}

func (u *UI) trap(w http.ResponseWriter, r *http.Request, p domain.Project) {
	rows, traps, err := u.rows(r, p, store.BiteFilter{TrapID: r.PathValue("id"), Limit: 100})
	if err != nil {
		u.fail(w, err)
		return
	}
	var sum *domain.TrapSummary
	for i := range traps {
		if traps[i].ID == r.PathValue("id") {
			sum = &traps[i]
		}
	}
	if sum == nil {
		u.fail(w, store.ErrNotFound)
		return
	}
	art, err := trap.Render(sum.Trap, u.Service.Endpoints)
	if err != nil {
		u.fail(w, err)
		return
	}
	u.render(w, r, "trap", 200, page{Project: &p, Section: "traps", Trap: sum.Trap, Summary: *sum, Artifact: art, Bites: rows})
}

func (u *UI) trapDisable(w http.ResponseWriter, r *http.Request, p domain.Project) {
	if err := u.Service.Store.DisableTrap(r.Context(), p.ID, r.PathValue("id"), u.Service.Now()); err != nil {
		u.fail(w, err)
		return
	}
	http.Redirect(w, r, "/traps/"+r.PathValue("id"), http.StatusSeeOther)
}

func (u *UI) sinks(w http.ResponseWriter, r *http.Request, p domain.Project) {
	sinks, err := u.Service.Store.ListSinks(r.Context(), p.ID)
	if err != nil {
		u.fail(w, err)
		return
	}
	u.render(w, r, "sinks", 200, page{Project: &p, Section: "alerts", Sinks: sinks})
}

func flash(w http.ResponseWriter, r *http.Request, msg string, isErr bool) {
	kind := "i"
	if isErr {
		kind = "e"
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	http.SetCookie(w, &http.Cookie{Name: flashCookie, Value: kind + ":" + url.QueryEscape(msg), Path: "/", MaxAge: 60, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/sinks", http.StatusSeeOther)
}

func (u *UI) sinkCreate(w http.ResponseWriter, r *http.Request, p domain.Project) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	_, err := u.Service.CreateSink(r.Context(), p.ID, api.SinkInput{Kind: r.PostFormValue("kind"), URL: r.PostFormValue("url"), Secret: r.PostFormValue("secret")})
	var bad api.InputError
	switch {
	case errors.As(err, &bad):
		flash(w, r, bad.Error(), true)
	case err != nil:
		u.fail(w, err)
	default:
		flash(w, r, "Destination added. Send a test to check it.", false)
	}
}

func (u *UI) sinkTest(w http.ResponseWriter, r *http.Request, p domain.Project) {
	err := u.Service.TestSink(r.Context(), p.ID, r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		u.fail(w, err)
	case err != nil:
		flash(w, r, "Test not delivered: "+err.Error(), true)
	default:
		flash(w, r, "Test alert delivered.", false)
	}
}

func (u *UI) sinkDelete(w http.ResponseWriter, r *http.Request, p domain.Project) {
	if err := u.Service.Store.DeleteSink(r.Context(), p.ID, r.PathValue("id")); err != nil {
		u.fail(w, err)
		return
	}
	flash(w, r, "Destination removed.", false)
}
