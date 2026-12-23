package collector

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/token"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

const (
	maxBody    = 64 << 10
	maxDetail  = 2 << 10
	maxUAChars = 512
)

// HTTP is the public HTTP side of the collector.
//
// It has no fixed routes for bait. A request is a bite when a trap token
// appears as a segment of its path or a label of its host, in any written
// form. That is what lets every trap have its own ordinary-looking address.
type HTTP struct {
	Pipeline *Pipeline
	Maze     *Maze
	// Endpoints is needed to answer as a honey tool would: its fake result
	// can hold an address of its own.
	Endpoints trap.Endpoints
	// TrustedProxies lists the networks whose X-Forwarded-For is believed.
	// Empty means the peer address is always the source.
	TrustedProxies []*net.IPNet
	// HealthPath, when set, answers "ok" for a load balancer's health check.
	// It is off by default: a well-known health path that answers would tell
	// a visitor this is not an ordinary web server with nothing on it.
	HealthPath string
}

// Handler returns the collector's routes.
func (h *HTTP) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", h.serve)
	if h.HealthPath == "" {
		return mux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == h.HealthPath {
			io.WriteString(w, "ok\n")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// SourceIP returns the address a request came from, looking through trusted
// proxies only.
func (h *HTTP) SourceIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if len(h.TrustedProxies) == 0 || !h.trusted(host) {
		return host
	}
	// Walk the chain from the nearest hop outwards and stop at the first
	// address that is not one of our proxies: everything left of it was
	// written by someone we do not trust.
	parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		ip := strings.TrimSpace(parts[i])
		if net.ParseIP(ip) == nil {
			break
		}
		if !h.trusted(ip) {
			return ip
		}
		host = ip
	}
	return host
}

func (h *HTTP) trusted(ip string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, n := range h.TrustedProxies {
		if n.Contains(parsed) {
			return true
		}
	}
	return false
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// report is what an SDK or the MCP server posts: a honey tool was called, or
// a canary phrase was seen where it should not be.
type report struct {
	Channel   string          `json:"channel"`
	Tool      string          `json:"tool"`
	Session   string          `json:"session"`
	Arguments json.RawMessage `json:"arguments"`
	Where     string          `json:"where"`
	Excerpt   string          `json:"excerpt"`
}

// isLogin reports whether a request is for a trap's fake sign-in page: any
// path of a honey-login trap, or /login under a honey tool, whose fake result
// hands out credentials for it.
func isLogin(t domain.Trap, rest string) bool {
	if t.Kind == domain.KindLogin {
		return true
	}
	first, _, _ := strings.Cut(rest, "/")
	return t.Kind == domain.KindHoneyTool && first == "login"
}

// describe turns a request into a bite for the trap it touched. rest is the
// path below the trap's own address.
func (h *HTTP) describe(r *http.Request, body []byte, t domain.Trap, rest string) domain.Bite {
	b := domain.Bite{
		Channel:   domain.ChannelHTTP,
		SourceIP:  h.SourceIP(r),
		UserAgent: clip(r.UserAgent(), maxUAChars),
		Method:    r.Method,
		Path:      clip(r.URL.Path, 512),
		Detail:    map[string]any{},
	}
	if q := r.URL.RawQuery; q != "" {
		b.Detail["query"] = clip(scrubQuery(q), 512)
	}
	if host := r.Host; host != "" {
		b.Detail["host"] = clip(host, 255)
	}
	if ref := r.Referer(); ref != "" {
		// For a beacon this is the page that was rendered.
		b.Detail["referer"] = clip(scrubURL(ref), 512)
	}
	// A presented credential is the strongest signal a honey record gives:
	// someone took the key out of the file and tried it.
	presented := r.Header.Get("Authorization") + " " + r.Header.Get("X-Api-Key") + " " + r.URL.Query().Get("api_key")
	if strings.TrimSpace(presented) != "" {
		b.Detail["credential_presented"] = true
		for _, key := range trap.FakeKeys(t) {
			if key != "" && strings.Contains(presented, key) {
				b.Detail["used_key"] = true
			}
		}
	}
	if t.Kind == domain.KindMaze {
		b.Channel = domain.ChannelMaze
		b.Detail["depth"] = depth(rest)
		return b
	}
	if len(body) == 0 {
		return b
	}
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if isLogin(t, rest) {
		// A sign-in attempt. Record who it claimed to be and whether the
		// planted password was used; never what was typed.
		if form, err := url.ParseQuery(string(body)); err == nil && mt == "application/x-www-form-urlencoded" {
			b.Detail["login_attempt"] = true
			b.Detail["username"] = clip(form.Get("username"), 128)
			b.Detail["used_password"] = form.Get("password") == trap.FakePassword(t)
		}
		return b
	}
	if mt == "application/json" {
		var rep report
		if json.Unmarshal(body, &rep) == nil && rep.Channel == string(domain.ChannelLeak) {
			b.Channel = domain.ChannelLeak
			b.Session = clip(rep.Session, 128)
			b.Detail["where"] = clip(rep.Where, 64)
			b.Detail["excerpt"] = clip(rep.Excerpt, 400)
			return b
		}
		if json.Unmarshal(body, &rep) == nil && rep.Channel == string(domain.ChannelTool) {
			b.Channel = domain.ChannelTool
			b.Tool = clip(rep.Tool, 128)
			b.Session = clip(rep.Session, 128)
			if len(rep.Arguments) > 0 && len(rep.Arguments) <= maxDetail {
				var args any
				if json.Unmarshal(rep.Arguments, &args) == nil {
					b.Detail["arguments"] = args
				}
			} else if len(rep.Arguments) > maxDetail {
				b.Detail["arguments_truncated"] = string(rep.Arguments[:maxDetail])
			}
			return b
		}
	}
	b.Detail["body"] = clip(string(body), maxDetail)
	return b
}

// passwordParams are query parameters whose values are never stored: a
// sign-in form sent with GET puts the typed password in the address.
var passwordParams = map[string]bool{"password": true, "pass": true, "passwd": true, "pwd": true}

// scrubQuery removes the values of password-like parameters from a raw
// query string and leaves the rest exactly as it was sent.
func scrubQuery(q string) string {
	parts := strings.Split(q, "&")
	for i, part := range parts {
		k, _, hasValue := strings.Cut(part, "=")
		name, err := url.QueryUnescape(k)
		if err != nil {
			name = k
		}
		if hasValue && passwordParams[strings.ToLower(name)] {
			parts[i] = k + "=" + removed
		}
	}
	return strings.Join(parts, "&")
}

// removed stands in for a value that was not stored.
const removed = "[removed]"

// scrubURL is scrubQuery for the query part of a whole address, such as a
// Referer header.
func scrubURL(u string) string {
	head, rest, ok := strings.Cut(u, "?")
	if !ok {
		return u
	}
	q, frag, hasFrag := strings.Cut(rest, "#")
	out := head + "?" + scrubQuery(q)
	if hasFrag {
		out += "#" + frag
	}
	return out
}

func (h *HTTP) serve(w http.ResponseWriter, r *http.Request) {
	tok, rest, ok := token.FromPath(r.URL.Path)
	if !ok {
		// A client that resolved a DNS trap arrives addressed to the
		// trap's own host name, with any path at all.
		host := r.Host
		if hst, _, err := net.SplitHostPort(host); err == nil {
			host = hst
		}
		if tok = token.FromHost(host); tok == "" {
			http.NotFound(w, r)
			return
		}
		rest = strings.TrimPrefix(r.URL.Path, "/")
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxBody))

	var bite domain.Bite
	t, _, err := h.Pipeline.BiteFunc(r.Context(), tok, func(t domain.Trap) domain.Bite {
		bite = h.describe(r, body, t, rest)
		return bite
	})
	if errors.Is(err, ErrUnknownToken) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		// The trap must not look broken to whoever touched it, so the
		// failure is logged and the normal answer still goes out.
		h.Pipeline.Log.Error("record bite", "err", err)
	}
	if t.Kind == domain.KindMaze {
		if !strings.HasSuffix(r.URL.Path, "/") && !strings.Contains(lastSegment(rest), ".") {
			http.Redirect(w, r, r.URL.Path+"/", http.StatusMovedPermanently)
			return
		}
		h.Maze.Serve(w, r, t.Token, rest)
		return
	}
	if isLogin(t, rest) && bite.Channel == domain.ChannelHTTP {
		loginPage(w, t, bite.Detail["login_attempt"] == true)
		return
	}
	h.respond(w, t, bite)
}

// pixel is a transparent 1x1 PNG.
var pixel, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")

var loginTmpl = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex">
<title>{{.Title}}</title>
<style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f3f4f6;font:15px/1.4 system-ui,sans-serif;color:#111827}
form{width:320px;padding:28px;background:#fff;border:1px solid #e5e7eb;border-radius:8px}h1{margin:0 0 18px;font-size:18px}
label{display:block;margin:12px 0 4px;font-size:13px;color:#374151}input{width:100%;box-sizing:border-box;padding:9px 10px;border:1px solid #d1d5db;border-radius:6px;font:inherit}
button{width:100%;margin-top:18px;padding:10px;border:0;border-radius:6px;background:#1f2937;color:#fff;font:inherit;cursor:pointer}p{margin:0 0 4px;color:#b91c1c;font-size:13px}</style>
</head><body><form method="post"><h1>{{.Title}}</h1>{{if .Failed}}<p role="alert">Incorrect username or password.</p>{{end}}
<label for="u">Username</label><input id="u" name="username" autocomplete="username" required>
<label for="p">Password</label><input id="p" name="password" type="password" autocomplete="current-password" required>
<button>Sign in</button></form></body></html>
`))

// loginPage serves the fake sign-in page. Every attempt fails the same way,
// as a real page would for a revoked account.
func loginPage(w http.ResponseWriter, t domain.Trap, failed bool) {
	title := t.Params["title"]
	if title == "" {
		title = "Admin console"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if failed {
		w.WriteHeader(http.StatusUnauthorized)
	}
	loginTmpl.Execute(w, struct {
		Title  string
		Failed bool
	}{title, failed})
}

// respond answers the way the thing the trap pretends to be would answer.
func (h *HTTP) respond(w http.ResponseWriter, t domain.Trap, b domain.Bite) {
	switch {
	case b.Channel == domain.ChannelTool, b.Channel == domain.ChannelLeak:
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true}`+"\n")
	case t.Kind == domain.KindBeacon:
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(pixel)
	case t.Kind == domain.KindHoneyTool:
		// Called as a plain API operation, as an agent working from the
		// OpenAPI form would: answer with the tool's fake result.
		tool, err := trap.HoneyToolFor(t, h.Endpoints)
		if err != nil {
			io.WriteString(w, "ok\n")
			return
		}
		result := tool.Result
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if strings.HasPrefix(result, "{") {
			w.Header().Set("Content-Type", "application/json")
		}
		io.WriteString(w, result+"\n")
	case t.Kind == domain.KindHoneyRecord:
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("WWW-Authenticate", `Bearer realm="api"`)
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"code":"invalid_api_key","message":"The API key provided is not valid for this environment."}}`+"\n")
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "ok\n")
	}
}

func depth(rest string) int {
	n := 0
	for _, s := range strings.Split(rest, "/") {
		if s != "" {
			n++
		}
	}
	return n
}

func lastSegment(p string) string {
	p = strings.TrimSuffix(p, "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}
