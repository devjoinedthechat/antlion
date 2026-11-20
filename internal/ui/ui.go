// Package ui is the dashboard. It is rendered on the server and embedded in
// the binary, so a self-hosted antlion needs nothing but the one file.
package ui

import (
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/devjoinedthechat/antlion/internal/api"
	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

//go:embed templates/*.html
var files embed.FS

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
}

// New parses the templates.
func New(svc *api.Service, cookieKey []byte) *UI {
	u := &UI{Service: svc, CookieKey: cookieKey, pages: map[string]*template.Template{}}
	funcs := template.FuncMap{
		"ago":   func(t time.Time) string { return ago(svc.Now().Sub(t)) },
		"deref": func(t *time.Time) time.Time { return *t },
		"what":  what,
		"add":   func(a, b int) int { return a + b },
		"span": func(first, last time.Time) string {
			a, b := ago(svc.Now().Sub(first)), ago(svc.Now().Sub(last))
			if a == b {
				return a
			}
			return a + " to " + b
		},
	}
	for _, page := range []string{"login", "index", "bites", "map", "trap_new", "trap", "sinks"} {
		u.pages[page] = template.Must(template.New("").Funcs(funcs).ParseFS(files, "templates/base.html", "templates/"+page+".html"))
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

// what describes a bite in a few words for the table.
func what(b domain.Bite) string {
	switch b.Channel {
	case domain.ChannelTool:
		s := "called " + b.Tool
		if b.Session != "" {
			s += " in session " + b.Session
		}
		return s
	case domain.ChannelDNS:
		return "looked up " + b.DNSName + " (" + b.DNSType + ")"
	default:
		s := b.Method + " " + b.Path
		if used, _ := b.Detail["used_key"].(bool); used {
			s += " with the trap's fake key"
		}
		return s
	}
}

// Handler returns the dashboard routes.
func (u *UI) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", u.loginPage)
	mux.HandleFunc("POST /login", u.login)
	mux.HandleFunc("POST /logout", u.logout)
	mux.HandleFunc("GET /{$}", u.session(u.index))
	mux.HandleFunc("GET /bites", u.session(u.bites))
	mux.HandleFunc("GET /map", u.session(u.mapPage))
	mux.HandleFunc("GET /traps/new", u.session(u.trapNew))
	mux.HandleFunc("POST /traps", u.session(u.trapCreate))
	mux.HandleFunc("GET /traps/{id}", u.session(u.trap))
	mux.HandleFunc("POST /traps/{id}/disable", u.session(u.trapDisable))
	mux.HandleFunc("GET /sinks", u.session(u.sinks))
	mux.HandleFunc("POST /sinks", u.session(u.sinkCreate))
	mux.HandleFunc("POST /sinks/{id}/test", u.session(u.sinkTest))
	mux.HandleFunc("POST /sinks/{id}/delete", u.session(u.sinkDelete))
	// Every state change is a POST, and a POST from another site is refused
	// here before it can ride on the session cookie.
	guarded := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		guarded.ServeHTTP(w, r)
	})
}

func (u *UI) sign(projectID string, exp int64) string {
	mac := hmac.New(sha256.New, u.CookieKey)
	fmt.Fprintf(mac, "%s.%d", projectID, exp)
	return fmt.Sprintf("%s.%d.%s", projectID, exp, hex.EncodeToString(mac.Sum(nil)))
}

func (u *UI) verify(value string) (projectID string, ok bool) {
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return "", false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || u.Service.Now().Unix() > exp {
		return "", false
	}
	if !hmac.Equal([]byte(u.sign(parts[0], exp)), []byte(value)) {
		return "", false
	}
	return parts[0], true
}

type page struct {
	Project  *domain.Project
	Flash    string
	FlashErr bool
	Traps    []domain.TrapSummary
	Bites    []biteRow
	Trap     domain.Trap
	Artifact trap.Artifact
	Sinks    []domain.Sink
	Presets  []string
	Styles   []string
	HasDNS   bool
	Map      *mapView
}

type biteRow struct {
	Bite     domain.Bite
	TrapName string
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
		c, err := r.Cookie(cookieName)
		if err == nil {
			if id, ok := u.verify(c.Value); ok {
				if p, err := u.Service.Store.ProjectByID(r.Context(), id); err == nil {
					next(w, r, p)
					return
				}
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
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: u.sign(p.ID, exp.Unix()), Path: "/", Expires: exp,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (u *UI) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (u *UI) rows(r *http.Request, p domain.Project, f store.BiteFilter) ([]biteRow, []domain.TrapSummary, error) {
	traps, err := u.Service.Store.ListTraps(r.Context(), p.ID)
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

func (u *UI) index(w http.ResponseWriter, r *http.Request, p domain.Project) {
	rows, traps, err := u.rows(r, p, store.BiteFilter{Limit: 15})
	if err != nil {
		u.fail(w, err)
		return
	}
	u.render(w, r, "index", 200, page{Project: &p, Traps: traps, Bites: rows})
}

func (u *UI) bites(w http.ResponseWriter, r *http.Request, p domain.Project) {
	rows, _, err := u.rows(r, p, store.BiteFilter{Limit: 200})
	if err != nil {
		u.fail(w, err)
		return
	}
	u.render(w, r, "bites", 200, page{Project: &p, Bites: rows})
}

func (u *UI) trapNew(w http.ResponseWriter, r *http.Request, p domain.Project) {
	u.render(w, r, "trap_new", 200, page{Project: &p, Presets: trap.HoneyToolPresets(), Styles: trap.InstructionStyles(), HasDNS: u.Service.Endpoints.Zone() != ""})
}

// paramFor is the one form field each kind reads.
var paramFor = map[domain.Kind]string{
	domain.KindHoneyTool:   "preset",
	domain.KindInstruction: "style",
	domain.KindHoneyRecord: "service",
	domain.KindHiddenLink:  "label",
}

func (u *UI) trapCreate(w http.ResponseWriter, r *http.Request, p domain.Project) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	in := api.TrapInput{Kind: domain.Kind(r.PostFormValue("kind")), Name: r.PostFormValue("name"), Note: r.PostFormValue("note"),
		Location: r.PostFormValue("location"), Params: map[string]string{}}
	fields := []string{trap.ParamBase, trap.ParamPath}
	if field, ok := paramFor[in.Kind]; ok {
		fields = append(fields, field)
	}
	for _, field := range fields {
		if v := strings.TrimSpace(r.PostFormValue(field)); v != "" {
			in.Params[field] = v
		}
	}
	t, _, err := u.Service.CreateTrap(r.Context(), p.ID, in)
	var bad api.InputError
	if errors.As(err, &bad) {
		u.render(w, r, "trap_new", http.StatusBadRequest, page{Project: &p, Flash: bad.Error(), FlashErr: true,
			Presets: trap.HoneyToolPresets(), Styles: trap.InstructionStyles(), HasDNS: u.Service.Endpoints.Zone() != ""})
		return
	}
	if err != nil {
		u.fail(w, err)
		return
	}
	http.Redirect(w, r, "/traps/"+t.ID, http.StatusSeeOther)
}

func (u *UI) trap(w http.ResponseWriter, r *http.Request, p domain.Project) {
	t, err := u.Service.Store.TrapByID(r.Context(), p.ID, r.PathValue("id"))
	if err != nil {
		u.fail(w, err)
		return
	}
	art, err := trap.Render(t, u.Service.Endpoints)
	if err != nil {
		u.fail(w, err)
		return
	}
	rows, _, err := u.rows(r, p, store.BiteFilter{TrapID: t.ID, Limit: 100})
	if err != nil {
		u.fail(w, err)
		return
	}
	u.render(w, r, "trap", 200, page{Project: &p, Trap: t, Artifact: art, Bites: rows})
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
	u.render(w, r, "sinks", 200, page{Project: &p, Sinks: sinks})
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
