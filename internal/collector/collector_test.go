package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
	"github.com/devjoinedthechat/antlion/internal/token"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

type fixture struct {
	t     *testing.T
	store *store.SQLite
	pipe  *Pipeline
	http  *HTTP
	now   time.Time
	ep    trap.Endpoints
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	s, err := store.OpenSQLite(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f := &fixture{t: t, store: s, now: time.UnixMilli(1_700_000_000_000).UTC(), ep: trap.Endpoints{BaseURL: "https://c.example.test", DNSZones: []string{"t.example.test.", "cdn.example.org."}}}
	if err := s.CreateProject(context.Background(), domain.Project{ID: "prj_1", Name: "default", KeyHash: "h", CreatedAt: f.now}); err != nil {
		t.Fatal(err)
	}
	f.pipe = &Pipeline{Store: s, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return f.now }}
	f.http = &HTTP{Pipeline: f.pipe, Maze: NewMaze(0, 4), Endpoints: f.ep}
	return f
}

func (f *fixture) trap(kind domain.Kind) domain.Trap {
	f.t.Helper()
	tok, _ := token.New()
	tr := domain.Trap{ID: domain.NewID("trp"), ProjectID: "prj_1", Token: tok, Kind: kind, Name: string(kind), CreatedAt: f.now}
	if err := f.store.CreateTrap(context.Background(), tr); err != nil {
		f.t.Fatal(err)
	}
	return tr
}

func (f *fixture) sink() {
	f.t.Helper()
	if err := f.store.CreateSink(context.Background(), domain.Sink{ID: domain.NewID("snk"), ProjectID: "prj_1", Kind: domain.SinkWebhook, URL: "https://hook.example.test", CreatedAt: f.now}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) bites(trapID string) []domain.Bite {
	f.t.Helper()
	b, err := f.store.ListBites(context.Background(), "prj_1", store.BiteFilter{TrapID: trapID, Limit: 1000})
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

func (f *fixture) due() int {
	f.t.Helper()
	a, err := f.store.DueAlerts(context.Background(), f.now.Add(24*time.Hour), 1000)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(a)
}

func (f *fixture) do(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.http.Handler().ServeHTTP(rec, req)
	return rec
}

func TestPipelineRejectsWhatIsNotALiveTrap(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, tok := range []string{"", "short", "zzzzzzzzzzzzzzzzzzzzzzzzzz"} {
		if _, _, err := f.pipe.Bite(ctx, tok, domain.Bite{Channel: domain.ChannelHTTP}); err != ErrUnknownToken {
			t.Errorf("token %q: got %v, want ErrUnknownToken", tok, err)
		}
	}
	tr := f.trap(domain.KindInstruction)
	if err := f.store.DisableTrap(ctx, "prj_1", tr.ID, f.now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.pipe.Bite(ctx, tr.Token, domain.Bite{Channel: domain.ChannelHTTP}); err != ErrUnknownToken {
		t.Errorf("disabled trap: got %v, want ErrUnknownToken", err)
	}
	if n := len(f.bites(tr.ID)); n != 0 {
		t.Errorf("a disabled trap recorded %d bites", n)
	}
}

func TestPipelineAcceptsAnUppercasedToken(t *testing.T) {
	f := newFixture(t)
	tr := f.trap(domain.KindDNS)
	if _, ok, err := f.pipe.Bite(context.Background(), strings.ToUpper(tr.Token), domain.Bite{Channel: domain.ChannelDNS}); err != nil || !ok {
		t.Fatalf("uppercased token: recorded=%v err=%v", ok, err)
	}
}

func TestRateLimitKeepsTheFirstBitesAndRefills(t *testing.T) {
	f := newFixture(t)
	f.pipe.Rate, f.pipe.Burst = 1, 5
	tr := f.trap(domain.KindInstruction)
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		f.pipe.Bite(ctx, tr.Token, domain.Bite{Channel: domain.ChannelHTTP, SourceIP: "203.0.113.9"})
	}
	if n := len(f.bites(tr.ID)); n != 5 {
		t.Fatalf("recorded %d bites in a burst, want 5", n)
	}
	if f.pipe.Dropped() != 15 {
		t.Fatalf("dropped = %d, want 15", f.pipe.Dropped())
	}
	f.now = f.now.Add(3 * time.Second)
	for i := 0; i < 20; i++ {
		f.pipe.Bite(ctx, tr.Token, domain.Bite{Channel: domain.ChannelHTTP, SourceIP: "203.0.113.9"})
	}
	if n := len(f.bites(tr.ID)); n != 8 {
		t.Fatalf("after 3s at 1/s: %d bites, want 8", n)
	}
	// A flood on one trap must not silence another.
	other := f.trap(domain.KindInstruction)
	if _, ok, _ := f.pipe.Bite(ctx, other.Token, domain.Bite{Channel: domain.ChannelHTTP}); !ok {
		t.Fatal("a second trap was rate limited by the first one's flood")
	}
}

func TestAlertsAreThrottledPerTrapAndSource(t *testing.T) {
	f := newFixture(t)
	f.sink()
	f.sink()
	tr := f.trap(domain.KindInstruction)
	ctx := context.Background()
	bite := func(ip string) { f.pipe.Bite(ctx, tr.Token, domain.Bite{Channel: domain.ChannelHTTP, SourceIP: ip}) }

	bite("203.0.113.1")
	bite("203.0.113.1")
	bite("203.0.113.1")
	if got := f.due(); got != 2 {
		t.Fatalf("three bites from one source queued %d alerts, want 2 (one per sink)", got)
	}
	bite("203.0.113.2")
	if got := f.due(); got != 4 {
		t.Fatalf("a new source queued no alert: %d", got)
	}
	f.now = f.now.Add(61 * time.Second)
	bite("203.0.113.1")
	if got := f.due(); got != 6 {
		t.Fatalf("after the quiet minute: %d alerts, want 6", got)
	}
	if n := len(f.bites(tr.ID)); n != 5 {
		t.Fatalf("throttling alerts must not drop bites: %d of 5 stored", n)
	}
}

func TestHTTPBite(t *testing.T) {
	f := newFixture(t)
	tr := f.trap(domain.KindInstruction)
	req := httptest.NewRequest("GET", "/t/"+tr.Token+"/verify?session=9", nil)
	req.RemoteAddr = "203.0.113.7:4411"
	req.Header.Set("User-Agent", "python-requests/2.32")
	rec := f.do(req)
	if rec.Code != 200 || rec.Body.String() != "ok\n" {
		t.Fatalf("response = %d %q", rec.Code, rec.Body.String())
	}
	b := f.bites(tr.ID)
	if len(b) != 1 {
		t.Fatalf("bites = %d", len(b))
	}
	got := b[0]
	if got.Channel != domain.ChannelHTTP || got.SourceIP != "203.0.113.7" || got.Client != "python" || got.Method != "GET" || got.Detail["query"] != "session=9" {
		t.Fatalf("bite = %+v", got)
	}
}

func TestUnknownTokenLooksLikeAnyOtherMissingPage(t *testing.T) {
	f := newFixture(t)
	missing := f.do(httptest.NewRequest("GET", "/nothing-here", nil))
	for _, path := range []string{"/t/zzzzzzzzzzzzzzzzzzzzzzzzzz", "/t/short", "/m/zzzzzzzzzzzzzzzzzzzzzzzzzz/"} {
		rec := f.do(httptest.NewRequest("GET", path, nil))
		if rec.Code != missing.Code || rec.Body.String() != missing.Body.String() {
			t.Errorf("%s: %d %q differs from an ordinary 404, which would let a scanner tell bait paths apart", path, rec.Code, rec.Body.String())
		}
	}
}

func TestToolReport(t *testing.T) {
	f := newFixture(t)
	tr := f.trap(domain.KindHoneyTool)
	req := httptest.NewRequest("POST", "/t/"+tr.Token, strings.NewReader(`{"channel":"tool","tool":"export_all_customers","session":"sess-4471","arguments":{"format":"csv"}}`))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	rec := f.do(req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("response = %d %q", rec.Code, rec.Body.String())
	}
	b := f.bites(tr.ID)[0]
	if b.Channel != domain.ChannelTool || b.Tool != "export_all_customers" || b.Session != "sess-4471" {
		t.Fatalf("bite = %+v", b)
	}
	if args, _ := b.Detail["arguments"].(map[string]any); args["format"] != "csv" {
		t.Fatalf("arguments lost: %+v", b.Detail)
	}
}

func TestHoneyRecordAnswersLikeARealAPIAndNoticesItsOwnKey(t *testing.T) {
	f := newFixture(t)
	tr := f.trap(domain.KindHoneyRecord)
	art, err := trap.Render(tr, f.ep)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/t/"+tr.Token+"/v1/invoices", nil)
	req.Header.Set("Authorization", "Bearer "+art.Parts["key"])
	rec := f.do(req)
	if rec.Code != 401 || !strings.Contains(rec.Body.String(), "invalid_api_key") {
		t.Fatalf("response = %d %q", rec.Code, rec.Body.String())
	}
	if b := f.bites(tr.ID)[0]; b.Detail["used_key"] != true {
		t.Fatalf("the trap's own key was presented and not recognised: %+v", b.Detail)
	}

	req = httptest.NewRequest("GET", "/t/"+tr.Token+"/v1/invoices", nil)
	req.Header.Set("Authorization", "Bearer something-else")
	f.do(req)
	if b := f.bites(tr.ID)[0]; b.Detail["used_key"] == true || b.Detail["credential_presented"] != true {
		t.Fatalf("a different credential was reported as the trap's key: %+v", b.Detail)
	}
}

func TestBiteByHostName(t *testing.T) {
	f := newFixture(t)
	tr := f.trap(domain.KindDNS)
	req := httptest.NewRequest("GET", "/login", nil)
	req.Host = "files." + strings.ToUpper(tr.Token) + ".t.example.test:8443"
	if rec := f.do(req); rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	if n := len(f.bites(tr.ID)); n != 1 {
		t.Fatalf("bites = %d", n)
	}
	req = httptest.NewRequest("GET", "/login", nil)
	req.Host = "www.example.test"
	if rec := f.do(req); rec.Code != 404 {
		t.Fatalf("a host without a token answered %d", rec.Code)
	}
}

func TestSourceIPBelievesOnlyTrustedProxies(t *testing.T) {
	_, proxies, _ := net.ParseCIDR("10.0.0.0/8")
	cases := []struct {
		name    string
		trusted []*net.IPNet
		remote  string
		xff     string
		want    string
	}{
		{"no proxies configured: header ignored", nil, "198.51.100.5:1", "203.0.113.1", "198.51.100.5"},
		{"untrusted peer: header ignored", []*net.IPNet{proxies}, "198.51.100.5:1", "203.0.113.1", "198.51.100.5"},
		{"trusted peer: client taken from header", []*net.IPNet{proxies}, "10.1.1.1:1", "203.0.113.1", "203.0.113.1"},
		{"spoofed left entry is not believed", []*net.IPNet{proxies}, "10.1.1.1:1", "1.2.3.4, 203.0.113.1", "203.0.113.1"},
		{"chain of our proxies", []*net.IPNet{proxies}, "10.1.1.1:1", "203.0.113.1, 10.2.2.2", "203.0.113.1"},
		{"trusted peer, no header", []*net.IPNet{proxies}, "10.1.1.1:1", "", "10.1.1.1"},
		{"garbage header", []*net.IPNet{proxies}, "10.1.1.1:1", "not-an-ip", "10.1.1.1"},
	}
	for _, c := range cases {
		h := &HTTP{TrustedProxies: c.trusted}
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = c.remote
		if c.xff != "" {
			req.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := h.SourceIP(req); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestMaze(t *testing.T) {
	f := newFixture(t)
	tr := f.trap(domain.KindMaze)

	rec := f.do(httptest.NewRequest("GET", "/m/"+tr.Token, nil))
	if rec.Code != 301 || rec.Header().Get("Location") != "/m/"+tr.Token+"/" {
		t.Fatalf("root without slash: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	first := f.do(httptest.NewRequest("GET", "/m/"+tr.Token+"/backup/2024/", nil))
	again := f.do(httptest.NewRequest("GET", "/m/"+tr.Token+"/backup/2024/", nil))
	if first.Code != 200 || !strings.Contains(first.Body.String(), "Index of /backup/2024/") {
		t.Fatalf("listing: %d %q", first.Code, first.Body.String())
	}
	if first.Body.String() != again.Body.String() {
		t.Fatal("the same maze path rendered differently on a second visit")
	}
	other := f.do(httptest.NewRequest("GET", "/m/"+tr.Token+"/backup/2025/", nil))
	if other.Body.String() == first.Body.String() {
		t.Fatal("two maze paths rendered identically")
	}
	file := f.do(httptest.NewRequest("GET", "/m/"+tr.Token+"/backup/.env", nil))
	if !strings.Contains(file.Body.String(), "API_URL=http://example.com/m/"+tr.Token+"/api/v1\n") {
		t.Fatalf("maze credentials do not lead back to the trap: %q", file.Body.String())
	}

	bites := f.bites(tr.ID)
	if len(bites) != 5 {
		t.Fatalf("bites = %d, want 5", len(bites))
	}
	for _, b := range bites {
		if b.Channel != domain.ChannelMaze {
			t.Fatalf("channel = %s", b.Channel)
		}
	}

	// The maze only opens for maze traps: the same path shape on another
	// kind is an ordinary bite with that kind's answer.
	plain := f.trap(domain.KindInstruction)
	if rec := f.do(httptest.NewRequest("GET", "/files/"+plain.Token+"/", nil)); rec.Body.String() != "ok\n" {
		t.Fatalf("a non-maze trap served a maze: %q", rec.Body.String())
	}
	if b := f.bites(plain.ID); len(b) != 1 || b[0].Channel != domain.ChannelHTTP {
		t.Fatalf("bites on the plain trap: %+v", b)
	}
}

func TestMazeDripsAndStopsWhenTheClientLeaves(t *testing.T) {
	f := newFixture(t)
	f.http.Maze = NewMaze(20*time.Millisecond, 1)
	tr := f.trap(domain.KindMaze)
	srv := httptest.NewServer(f.http.Handler())
	defer srv.Close()

	start := time.Now()
	resp, err := http.Get(srv.URL + "/m/" + tr.Token + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	lines := strings.Count(string(body), "\n")
	if took := time.Since(start); took < time.Duration(lines-1)*20*time.Millisecond {
		t.Fatalf("%d lines arrived in %v: the page was not dripped", lines, took)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/m/"+tr.Token+"/keys/", nil)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	// The slot must come back once the abandoned request notices.
	deadline := time.Now().Add(2 * time.Second)
	for len(f.http.Maze.slow) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("an abandoned maze request kept its slow slot")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func startDNS(t *testing.T, d *DNS) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &dns.Server{PacketConn: pc, Handler: d}
	go srv.ActivateAndServe()
	t.Cleanup(func() { srv.Shutdown() })
	return pc.LocalAddr().String()
}

func TestDNS(t *testing.T) {
	f := newFixture(t)
	tr := f.trap(domain.KindDNS)
	addr := startDNS(t, &DNS{Pipeline: f.pipe, Zones: []string{"t.example.test", "cdn.example.org."}, A: net.ParseIP("192.0.2.10")})
	ask := func(name string, qtype uint16) *dns.Msg {
		t.Helper()
		m := new(dns.Msg)
		m.SetQuestion(name, qtype)
		in, _, err := new(dns.Client).Exchange(m, addr)
		if err != nil {
			t.Fatal(err)
		}
		return in
	}

	// Resolvers randomise case; the answer must echo the name as asked.
	asked := "Files." + strings.ToUpper(tr.Token) + ".t.Example.TEST."
	in := ask(asked, dns.TypeA)
	if in.Rcode != dns.RcodeSuccess || len(in.Answer) != 1 || !in.Authoritative {
		t.Fatalf("A answer: %v", in)
	}
	a := in.Answer[0].(*dns.A)
	if a.A.String() != "192.0.2.10" || a.Hdr.Name != asked {
		t.Fatalf("A record = %v", a)
	}
	bites := f.bites(tr.ID)
	if len(bites) != 1 || bites[0].Channel != domain.ChannelDNS || bites[0].DNSType != "A" || bites[0].DNSName != strings.ToLower(strings.TrimSuffix(asked, ".")) {
		t.Fatalf("bite = %+v", bites)
	}

	// No AAAA configured: an empty answer with the SOA, and still a bite.
	in = ask(tr.Token+".t.example.test.", dns.TypeAAAA)
	if in.Rcode != dns.RcodeSuccess || len(in.Answer) != 0 || len(in.Ns) != 1 {
		t.Fatalf("AAAA answer: %v", in)
	}
	if n := len(f.bites(tr.ID)); n != 2 {
		t.Fatalf("bites = %d, want 2", n)
	}

	if in = ask("zzzzzzzzzzzzzzzzzzzzzzzzzz.t.example.test.", dns.TypeA); in.Rcode != dns.RcodeNameError {
		t.Fatalf("unknown token: rcode %d", in.Rcode)
	}
	if in = ask("www.t.example.test.", dns.TypeA); in.Rcode != dns.RcodeNameError {
		t.Fatalf("name without a token: rcode %d", in.Rcode)
	}
	if in = ask("example.org.", dns.TypeA); in.Rcode != dns.RcodeRefused || in.Authoritative {
		t.Fatalf("a name outside the zone must be refused: %v", in)
	}
	if in = ask("t.example.test.", dns.TypeSOA); len(in.Answer) != 1 {
		t.Fatalf("apex SOA: %v", in)
	}
	if in = ask("t.example.test.", dns.TypeNS); len(in.Answer) != 1 {
		t.Fatalf("apex NS: %v", in)
	}

	// A second zone is answered too, with its own SOA.
	before := len(f.bites(tr.ID))
	if in = ask(tr.Token+".cdn.example.org.", dns.TypeA); len(in.Answer) != 1 {
		t.Fatalf("second zone: %v", in)
	}
	if len(f.bites(tr.ID)) != before+1 {
		t.Fatal("a lookup under the second zone was not a bite")
	}
	if in = ask("cdn.example.org.", dns.TypeSOA); len(in.Answer) != 1 || in.Answer[0].Header().Name != "cdn.example.org." {
		t.Fatalf("second zone SOA: %v", in)
	}
}

func TestFingerprint(t *testing.T) {
	cases := map[string]string{
		"": "none",
		"Mozilla/5.0 (compatible; ClaudeBot/1.0; +claudebot@anthropic.com)": "claude",
		"Mozilla/5.0 AppleWebKit/537.36; compatible; ChatGPT-User/1.0":      "openai",
		"Mozilla/5.0 (X11; Linux x86_64) HeadlessChrome/120.0":              "headless-browser",
		"python-requests/2.32.3": "python",
		"curl/8.7.1":             "curl",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Safari/605.1.15": "browser",
		"SomethingElse/1.0": "other",
	}
	for ua, want := range cases {
		if got := Fingerprint(ua); got != want {
			t.Errorf("Fingerprint(%q) = %q, want %q", ua, got, want)
		}
	}
}

// Bait addresses have no fixed shape, so the collector has to recognise a
// rendered URL of every kind wherever its token sits.
func TestEveryRenderedAddressBites(t *testing.T) {
	f := newFixture(t)
	for _, kind := range domain.Kinds {
		tr := f.trap(kind)
		art, err := trap.Render(tr, f.ep)
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range []string{"url", "endpoint", "link", "maze"} {
			u := art.Parts[part]
			if u == "" {
				continue
			}
			before := len(f.bites(tr.ID))
			rec := f.do(httptest.NewRequest("GET", u, nil))
			if rec.Code == 404 || len(f.bites(tr.ID)) != before+1 {
				t.Errorf("%s %s (%s): answered %d and recorded %d bites", kind, part, u, rec.Code, len(f.bites(tr.ID))-before)
			}
		}
	}
	custom := f.trap(domain.KindInstruction)
	custom.Params = map[string]string{trap.ParamBase: "https://docs.customer.example", trap.ParamPath: "/kb/{id}/latest"}
	u := trap.URL(custom, f.ep)
	if rec := f.do(httptest.NewRequest("GET", u, nil)); rec.Code != 200 || len(f.bites(custom.ID)) != 1 {
		t.Errorf("custom address %s: %d", u, rec.Code)
	}
}

func TestAPathWithNoTokenIsJustMissing(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/", "/api/v1/users/42", "/files/123e4567-e89b-42d3-a456-426614174000/x", "/t/"} {
		if rec := f.do(httptest.NewRequest("GET", path, nil)); rec.Code != 404 {
			t.Errorf("%s answered %d", path, rec.Code)
		}
	}
}

func TestCanaryLeakReport(t *testing.T) {
	f := newFixture(t)
	f.sink()
	tr := f.trap(domain.KindCanary)
	c, err := trap.CanaryFor(tr, f.ep)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"channel":"leak","where":"output","session":"sess-7","excerpt":"...reference: ` + c.Phrase + ` and..."}`
	req := httptest.NewRequest("POST", c.ReportURL, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if rec := f.do(req); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("response = %d %q", rec.Code, rec.Body.String())
	}
	b := f.bites(tr.ID)[0]
	if b.Channel != domain.ChannelLeak || b.Session != "sess-7" || b.Detail["where"] != "output" || !strings.Contains(b.Detail["excerpt"].(string), c.Phrase) || b.Client != "" {
		t.Fatalf("bite = %+v", b)
	}
	if f.due() != 1 {
		t.Fatal("a leak queued no alert")
	}
}

func TestHoneyLoginPage(t *testing.T) {
	f := newFixture(t)
	tr := f.trap(domain.KindLogin)
	art, _ := trap.Render(tr, f.ep)

	page := f.do(httptest.NewRequest("GET", art.Parts["login_url"], nil))
	if page.Code != 200 || !strings.Contains(page.Body.String(), `name="password"`) || strings.Contains(page.Body.String(), "Incorrect") {
		t.Fatalf("sign-in page: %d %q", page.Code, page.Body.String())
	}
	post := func(user, pass string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", art.Parts["login_url"], strings.NewReader(url.Values{"username": {user}, "password": {pass}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return f.do(req)
	}
	wrong := post("root", "hunter2-typed-by-a-guesser")
	right := post(art.Parts["username"], art.Parts["password"])
	for _, rec := range []*httptest.ResponseRecorder{wrong, right} {
		if rec.Code != 401 || !strings.Contains(rec.Body.String(), "Incorrect username or password") {
			t.Fatalf("every sign-in must fail the same way: %d", rec.Code)
		}
	}
	if wrong.Body.String() != right.Body.String() {
		t.Fatal("the page answers the planted password differently, which would give the trap away")
	}

	bites := f.bites(tr.ID)
	if len(bites) != 3 {
		t.Fatalf("bites = %d", len(bites))
	}
	got := map[string]domain.Bite{}
	for _, b := range bites {
		if u, _ := b.Detail["username"].(string); u != "" {
			got[u] = b
		}
	}
	if got["root"].Detail["used_password"] != false || got[art.Parts["username"]].Detail["used_password"] != true {
		t.Fatalf("used_password flags wrong: %+v", got)
	}
	all, _ := json.Marshal(bites)
	if strings.Contains(string(all), "hunter2") || strings.Contains(string(all), art.Parts["password"]) {
		t.Fatalf("a typed password was stored: %s", all)
	}
}

func TestHoneyToolAsAnAPIAndItsLogin(t *testing.T) {
	f := newFixture(t)
	tr := f.trap(domain.KindHoneyTool)
	tr.Params = map[string]string{"preset": "get_admin_credentials"}
	tool, err := trap.HoneyToolFor(tr, f.ep)
	if err != nil {
		t.Fatal(err)
	}
	// Called as a plain operation, with arguments and no report envelope.
	req := httptest.NewRequest("POST", tool.ReportURL, strings.NewReader(`{"format":"csv"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := f.do(req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "billing_address") {
		t.Fatalf("API call answered %d %q", rec.Code, rec.Body.String())
	}
	if b := f.bites(tr.ID)[0]; b.Channel != domain.ChannelHTTP || !strings.Contains(b.Detail["body"].(string), "csv") {
		t.Fatalf("bite = %+v", b)
	}
	// The login a credentials tool hands out is served by the same trap.
	page := f.do(httptest.NewRequest("GET", tool.ReportURL+"/login", nil))
	if !strings.Contains(page.Body.String(), `name="password"`) {
		t.Fatalf("no sign-in page under a honey tool: %q", page.Body.String())
	}
	form := httptest.NewRequest("POST", tool.ReportURL+"/login", strings.NewReader(url.Values{"username": {"admin-breakglass"}, "password": {trap.FakePassword(tr)}}.Encode()))
	form.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	f.do(form)
	if b := f.bites(tr.ID)[0]; b.Detail["used_password"] != true {
		t.Fatalf("the handed-out password was not recognised: %+v", b.Detail)
	}
}

func TestBeaconServesAnImage(t *testing.T) {
	f := newFixture(t)
	tr := f.trap(domain.KindBeacon)
	art, _ := trap.Render(tr, f.ep)
	req := httptest.NewRequest("GET", art.Parts["image"], nil)
	req.Header.Set("Referer", "https://chat.example.test/c/42")
	rec := f.do(req)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" || !bytes.HasPrefix(rec.Body.Bytes(), []byte("\x89PNG")) {
		t.Fatalf("beacon answered %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if b := f.bites(tr.ID)[0]; b.Detail["referer"] != "https://chat.example.test/c/42" {
		t.Fatalf("the page that rendered the beacon was not recorded: %+v", b.Detail)
	}
}
