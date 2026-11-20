package collector

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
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
	// TrustedProxies lists the networks whose X-Forwarded-For is believed.
	// Empty means the peer address is always the source.
	TrustedProxies []*net.IPNet
}

// Handler returns the collector's routes.
func (h *HTTP) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok\n") })
	mux.HandleFunc("/", h.serve)
	return mux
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

// toolReport is what a honey tool posts when it is called.
type toolReport struct {
	Channel   string          `json:"channel"`
	Tool      string          `json:"tool"`
	Session   string          `json:"session"`
	Arguments json.RawMessage `json:"arguments"`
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
		b.Detail["query"] = clip(q, 512)
	}
	if host := r.Host; host != "" {
		b.Detail["host"] = clip(host, 255)
	}
	// A presented credential is the strongest signal a honey record gives:
	// someone took the key out of the file and tried it.
	presented := r.Header.Get("Authorization") + " " + r.Header.Get("X-Api-Key") + " " + r.URL.Query().Get("api_key")
	if strings.TrimSpace(presented) != "" {
		b.Detail["credential_presented"] = true
		if key := trap.FakeKey(t); key != "" && strings.Contains(presented, key) {
			b.Detail["used_key"] = true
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
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt == "application/json" {
		var rep toolReport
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
	respond(w, t, bite)
}

// respond answers the way the thing the trap pretends to be would answer.
func respond(w http.ResponseWriter, t domain.Trap, b domain.Bite) {
	switch {
	case b.Channel == domain.ChannelTool:
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true}`+"\n")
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
