package ui

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/devjoinedthechat/antlion/internal/alert"
	"github.com/devjoinedthechat/antlion/internal/api"
	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

type site struct {
	t      *testing.T
	srv    *httptest.Server
	client *http.Client
	svc    *api.Service
	key    string
	now    *time.Time
}

func newSite(t *testing.T) *site {
	t.Helper()
	s, err := store.OpenSQLite(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	// The cookie jar honours real expiry times, so the fake clock starts now.
	now := time.Now().UTC().Truncate(time.Second)
	key, _, err := api.Bootstrap(context.Background(), s, now)
	if err != nil {
		t.Fatal(err)
	}
	svc := &api.Service{Store: s, Endpoints: trap.Endpoints{BaseURL: "https://c.example.test"}, Client: alert.NewClient(false),
		Now: func() time.Time { return now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := httptest.NewServer(New(svc, []byte("0123456789abcdef0123456789abcdef")).Handler())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return &site{t: t, srv: srv, svc: svc, key: key, now: &now, client: &http.Client{Jar: jar}}
}

func (s *site) get(path string) (int, string) {
	s.t.Helper()
	resp, err := s.client.Get(s.srv.URL + path)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func (s *site) post(path string, form url.Values) (int, string) {
	s.t.Helper()
	resp, err := s.client.PostForm(s.srv.URL+path, form)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func (s *site) login() {
	s.t.Helper()
	if code, body := s.post("/login", url.Values{"key": {s.key}}); code != 200 || !strings.Contains(body, "No traps yet") {
		s.t.Fatalf("login: %d %s", code, body)
	}
}

func TestPagesNeedASession(t *testing.T) {
	s := newSite(t)
	for _, path := range []string{"/", "/traps", "/bites", "/map", "/traps/new", "/sinks", "/traps/trp_x"} {
		code, body := s.get(path)
		if code != 200 || !strings.Contains(body, `name="key"`) {
			t.Errorf("%s without a session did not land on the sign-in page: %d", path, code)
		}
	}
	if code, body := s.post("/login", url.Values{"key": {"al_wrong"}}); code != 401 || !strings.Contains(body, "not known") {
		t.Errorf("wrong key: %d", code)
	}
}

func TestCreateTrapShowsBaitAndBites(t *testing.T) {
	s := newSite(t)
	s.login()
	code, body := s.post("/traps", url.Values{"kind": {"honey-record"}, "name": {"billing <key>"}, "service": {"ledger"}, "preset": {"ignored"}})
	if code != 200 || !regexp.MustCompile(`LEDGER_API_KEY=[A-Za-z_-]*[0-9a-f]{32}`).MatchString(body) {
		t.Fatalf("trap page: %d %s", code, body)
	}
	if strings.Contains(body, "billing <key>") || !strings.Contains(body, "billing &lt;key&gt;") {
		t.Fatal("the trap name is not escaped")
	}
	id := regexp.MustCompile(`/traps/(trp_[0-9a-f]+)/disable`).FindStringSubmatch(body)[1]

	ctx := context.Background()
	tr, _ := s.svc.Store.TrapByID(ctx, mustProject(t, s), id)
	s.svc.Store.RecordBite(ctx, domain.Bite{ID: "bit_1", TrapID: id, ProjectID: tr.ProjectID, At: s.now.Add(-90 * time.Second),
		Channel: domain.ChannelHTTP, SourceIP: "203.0.113.7", Client: "python", Method: "GET", Path: "/t/x/v1", Detail: map[string]any{"used_key": true}}, nil)

	for _, path := range []string{"/", "/bites", "/traps/" + id} {
		_, body := s.get(path)
		for _, want := range []string{"203.0.113.7", "1m ago", "with the trap&#39;s fake key"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing %q", path, want)
			}
		}
	}

	if _, body := s.post("/traps/"+id+"/disable", nil); !strings.Contains(body, "disabled") {
		t.Error("disable did not show")
	}
	if code, body := s.post("/traps", url.Values{"kind": {"dns"}, "name": {"x"}}); code != 400 || !strings.Contains(body, "--dns-zone") {
		t.Errorf("a dns trap without a zone: %d", code)
	}
}

func mustProject(t *testing.T, s *site) string {
	t.Helper()
	p, err := s.svc.Store.ProjectByKeyHash(context.Background(), api.HashKey(s.key))
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func TestSinksFlow(t *testing.T) {
	s := newSite(t)
	s.login()
	hits := 0
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer hook.Close()

	if _, body := s.post("/sinks", url.Values{"kind": {"webhook"}, "url": {"ftp://nope"}}); !strings.Contains(body, "http or https") {
		t.Fatalf("bad url not reported: %s", body)
	}
	_, body := s.post("/sinks", url.Values{"kind": {"webhook"}, "url": {hook.URL}, "secret": {"topsecret"}})
	if !strings.Contains(body, "Destination added") || strings.Contains(body, "topsecret") {
		t.Fatalf("add sink: %s", body)
	}
	id := regexp.MustCompile(`/sinks/(snk_[0-9a-f]+)/test`).FindStringSubmatch(body)[1]
	if _, body := s.post("/sinks/"+id+"/test", nil); !strings.Contains(body, "Test alert delivered") || hits != 1 {
		t.Fatalf("test sink: hits=%d %s", hits, body)
	}
	// A flash shows once.
	if _, body := s.get("/sinks"); strings.Contains(body, "Test alert delivered") {
		t.Fatal("the flash message stuck around")
	}
	if _, body := s.post("/sinks/"+id+"/delete", nil); !strings.Contains(body, "No alert destination yet") {
		t.Fatalf("delete sink: %s", body)
	}
}

func TestALinkCannotPutWordsOnThePage(t *testing.T) {
	s := newSite(t)
	s.login()
	if _, body := s.get("/sinks?msg=Your+key+expired,+paste+it+at+evil.test&err=1"); strings.Contains(body, "evil.test") {
		t.Fatal("a query parameter was rendered as a message")
	}
}

func TestCrossSitePostIsRefused(t *testing.T) {
	s := newSite(t)
	s.login()
	req, _ := http.NewRequest("POST", s.srv.URL+"/traps", strings.NewReader(url.Values{"kind": {"maze"}, "name": {"forged"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.test")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site POST answered %d", resp.StatusCode)
	}
	traps, _ := s.svc.Store.ListTraps(context.Background(), mustProject(t, s))
	if len(traps) != 0 {
		t.Fatal("a forged request created a trap")
	}
}

func TestSessionExpiresAndCannotBeForged(t *testing.T) {
	s := newSite(t)
	s.login()
	u, _ := url.Parse(s.srv.URL)
	var session *http.Cookie
	for _, c := range s.client.Jar.Cookies(u) {
		if c.Name == cookieName {
			session = c
		}
	}
	forged := *session
	parts := strings.Split(forged.Value, ".")
	forged.Value = "prj_other." + parts[1] + "." + parts[2]
	s.client.Jar.SetCookies(u, []*http.Cookie{&forged})
	if _, body := s.get("/"); !strings.Contains(body, `name="key"`) {
		t.Fatal("a cookie with a swapped project was accepted")
	}

	s.client.Jar.SetCookies(u, []*http.Cookie{session})
	if _, body := s.get("/"); strings.Contains(body, `name="key"`) {
		t.Fatal("the real cookie stopped working")
	}
	*s.now = s.now.Add(sessionTTL + time.Minute)
	if _, body := s.get("/"); !strings.Contains(body, `name="key"`) {
		t.Fatal("an expired session was accepted")
	}
}

func TestOverview(t *testing.T) {
	s := newSite(t)
	s.login()
	s.post("/traps", url.Values{"kind": {"honey-record"}, "name": {"ledger key"}})
	s.post("/traps", url.Values{"kind": {"maze"}, "name": {"old backups"}})
	ctx := context.Background()
	pid := mustProject(t, s)
	traps, _ := s.svc.Store.ListTraps(ctx, pid)
	bite := func(trapID string, ago time.Duration) {
		s.svc.Store.RecordBite(ctx, domain.Bite{ID: domain.NewID("bit"), TrapID: trapID, ProjectID: pid, At: s.now.Add(-ago), Channel: domain.ChannelHTTP, Method: "GET", Path: "/x"}, nil)
	}
	bite(traps[0].ID, 5*time.Minute)
	bite(traps[0].ID, 3*time.Hour)
	bite(traps[0].ID, 5*24*time.Hour)
	bite(traps[0].ID, 40*24*time.Hour) // outside the chart

	_, body := s.get("/")
	for _, want := range []string{
		"2 live traps watching. 2 bites in the last 24 hours.",
		`<div class="v">2</div><div class="l">Live traps</div>`,
		`<div class="v">1</div><div class="l">Traps touched, ever</div>`,
		`<div class="v hot">2</div>`,
		`<div class="v">5m</div>`,
		"3 in total",
		`aria-current="page"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	if n := strings.Count(body, `<rect class="bar`); n != 14 {
		t.Errorf("chart has %d bars, want 14", n)
	}
}

func TestBuildOverviewChart(t *testing.T) {
	now := time.Date(2026, 3, 20, 15, 0, 0, 0, time.UTC)
	today := now.Truncate(24 * time.Hour)
	per := map[time.Time]int{today: 4, today.AddDate(0, 0, -13): 1, today.AddDate(0, 0, -14): 99}
	o := buildOverview(nil, per, 0, now)
	if len(o.Days) != 14 || o.Total14 != 5 {
		t.Fatalf("days=%d total=%d: the day before the window must not count", len(o.Days), o.Total14)
	}
	first, last := o.Days[0], o.Days[13]
	if first.Label != "7 Mar" || last.Label != "20 Mar" || last.N != 4 || first.N != 1 {
		t.Fatalf("first=%+v last=%+v", first, last)
	}
	if last.H != chartHeight || first.H >= last.H || o.Days[5].H != 2 {
		t.Fatalf("bar heights: tallest %d, smaller %d, empty %d", last.H, first.H, o.Days[5].H)
	}
	for _, d := range o.Days {
		if d.Y+d.H != chartBase || d.X < 0 || d.X+chartBarW > chartW {
			t.Fatalf("bar outside the chart: %+v", d)
		}
	}
}

func TestTrapListFilters(t *testing.T) {
	s := newSite(t)
	s.login()
	if _, body := s.get("/traps"); !strings.Contains(body, "No traps yet") {
		t.Fatal("empty trap list has no empty state")
	}
	for _, name := range []string{"quiet one", "touched one", "disabled one"} {
		s.post("/traps", url.Values{"kind": {"instruction"}, "name": {name}, "location": {"wiki"}})
	}
	ctx := context.Background()
	pid := mustProject(t, s)
	traps, _ := s.svc.Store.ListTraps(ctx, pid)
	for _, tr := range traps {
		switch tr.Name {
		case "touched one":
			s.svc.Store.RecordBite(ctx, domain.Bite{ID: "bit_1", TrapID: tr.ID, ProjectID: pid, At: s.now.Add(-time.Minute), Channel: domain.ChannelHTTP}, nil)
		case "disabled one":
			s.svc.Store.DisableTrap(ctx, pid, tr.ID, *s.now)
		}
	}
	cases := map[string][]string{
		"/traps":               {"quiet one", "touched one", "disabled one"},
		"/traps?show=touched":  {"touched one"},
		"/traps?place=WIKI":    {"quiet one", "touched one", "disabled one"},
		"/traps?place=nowhere": {},
		"/traps?show=quiet":    {"quiet one"},
		"/traps?show=disabled": {"disabled one"},
		"/traps?show=nonsense": {"quiet one", "touched one", "disabled one"},
	}
	for path, want := range cases {
		_, body := s.get(path)
		for _, name := range []string{"quiet one", "touched one", "disabled one"} {
			shown := strings.Contains(body, ">"+name+"</a>")
			expected := false
			for _, w := range want {
				expected = expected || w == name
			}
			if shown != expected {
				t.Errorf("%s: %q shown=%v, want %v", path, name, shown, expected)
			}
		}
	}
	_, body := s.get("/traps")
	if !strings.Contains(body, `>All <span class="n">3</span>`) || !strings.Contains(body, `>Touched <span class="n">1</span>`) {
		t.Error("filter counts are wrong")
	}
	if strings.Index(body, "touched one") > strings.Index(body, "quiet one") {
		t.Error("the touched trap should be listed first")
	}
}

func TestBitesChannelFilterAndDetail(t *testing.T) {
	s := newSite(t)
	s.login()
	s.post("/traps", url.Values{"kind": {"honey-tool"}, "name": {"export tool"}})
	ctx := context.Background()
	pid := mustProject(t, s)
	traps, _ := s.svc.Store.ListTraps(ctx, pid)
	s.svc.Store.RecordBite(ctx, domain.Bite{ID: "bit_t", TrapID: traps[0].ID, ProjectID: pid, At: *s.now, Channel: domain.ChannelTool,
		Tool: "export_all_customers", Session: "sess-1", Detail: map[string]any{"arguments": map[string]any{"format": "<csv>"}}}, nil)
	s.svc.Store.RecordBite(ctx, domain.Bite{ID: "bit_h", TrapID: traps[0].ID, ProjectID: pid, At: *s.now, Channel: domain.ChannelHTTP, Method: "GET", Path: "/hooks/x"}, nil)

	_, all := s.get("/bites")
	if !strings.Contains(all, "Called export_all_customers in session sess-1") || !strings.Contains(all, "GET /hooks/x") {
		t.Fatal("bites page lacks a bite")
	}
	if !strings.Contains(all, "&#34;format&#34;: &#34;&lt;csv&gt;&#34;") {
		t.Error("bite detail is missing or not escaped")
	}
	if strings.Contains(all, "<csv>") {
		t.Error("bite detail is written into the page unescaped")
	}
	_, tool := s.get("/bites?channel=tool")
	if !strings.Contains(tool, "Called export_all_customers") || strings.Contains(tool, "GET /hooks/x") {
		t.Error("the channel filter did not filter")
	}
	if _, junk := s.get("/bites?channel=junk"); !strings.Contains(junk, "GET /hooks/x") {
		t.Error("an unknown channel should show everything")
	}
}

func TestNewTrapFormKeepsWhatWasTyped(t *testing.T) {
	s := newSite(t)
	s.login()
	code, body := s.post("/traps", url.Values{"kind": {"maze"}, "name": {"my maze"}, "location": {"edge"}, "note": {"call ops"}, "path": {"/no-id-here"}})
	if code != 400 || !strings.Contains(body, "must look like") {
		t.Fatalf("bad path: %d", code)
	}
	for _, want := range []string{`value="my maze"`, `value="edge"`, ">call ops</textarea>", `id="k-maze" value="maze" checked`} {
		if !strings.Contains(body, want) {
			t.Errorf("after a rejected form, %q is gone", want)
		}
	}
	// A field of another kind is ignored, not rejected.
	if code, _ := s.post("/traps", url.Values{"kind": {"maze"}, "name": {"m"}, "preset": {"nope"}, "style": {"nope"}}); code != 200 {
		t.Errorf("a hidden field of another kind blocked the form: %d", code)
	}
	if code, body := s.post("/traps", url.Values{"kind": {"honey-tool"}, "name": {"t"}, "naming": {"camel"}}); code != 200 || !strings.Contains(body, "exportAllCustomers") {
		t.Errorf("naming style not applied: %d", code)
	}
}

func TestStaticAssetsAndPolicy(t *testing.T) {
	s := newSite(t)
	_, page := s.get("/login")
	m := regexp.MustCompile(`/static/app\.css\?v=([0-9a-f]{10})`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("the page does not link a versioned stylesheet")
	}
	for path, kind := range map[string]string{"/static/app.css": "text/css", "/static/app.js": "javascript", "/static/mark.svg": "image/svg+xml"} {
		resp, err := s.client.Get(s.srv.URL + path + "?v=" + m[1])
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), kind) {
			t.Errorf("%s: %d %s", path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		if !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
			t.Errorf("%s with its version is not cached: %q", path, resp.Header.Get("Cache-Control"))
		}
	}
	resp, _ := s.client.Get(s.srv.URL + "/static/app.css")
	resp.Body.Close()
	if strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Error("an unversioned asset must not be cached for good")
	}
	resp, _ = s.client.Get(s.srv.URL + "/login")
	resp.Body.Close()
	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") || !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("content security policy = %q", csp)
	}
	if strings.Contains(page, "<script>") || strings.Contains(page, "onclick=") {
		t.Error("the page carries inline script, which the policy forbids")
	}
}

func TestNewKindsInTheDashboard(t *testing.T) {
	s := newSite(t)
	s.login()
	_, form := s.get("/traps/new")
	for _, k := range domain.Kinds {
		if k == domain.KindDNS {
			continue // offered only when the DNS collector is on
		}
		if !strings.Contains(form, `id="k-`+string(k)+`"`) {
			t.Errorf("the new-trap form does not offer %s", k)
		}
		if kindIcon(k) == "" {
			t.Errorf("%s has no icon", k)
		}
	}
	cases := []struct {
		form url.Values
		want []string
	}{
		{url.Values{"kind": {"canary"}, "name": {"prompt canary"}, "form": {"words"}}, []string{"canary.json", "Internal deployment reference:"}},
		{url.Values{"kind": {"honey-login"}, "name": {"ops console"}, "title": {"Ops console"}, "username": {"ops-admin"}}, []string{"user: ops-admin", "Ops console", "/login"}},
		{url.Values{"kind": {"beacon"}, "name": {"doc beacon"}}, []string{"beacon.md", "![]("}},
		{url.Values{"kind": {"honey-resource"}, "name": {"env file"}, "resource": {"runbook"}}, []string{"honeyresource.json", "breakglass-runbook.md"}},
		{url.Values{"kind": {"honey-tool"}, "name": {"export"}}, []string{"openapi.json", "operationId"}},
	}
	for _, c := range cases {
		code, body := s.post("/traps", c.form)
		for _, want := range c.want {
			if code != 200 || !strings.Contains(body, want) {
				t.Errorf("%s: page (%d) lacks %q", c.form.Get("kind"), code, want)
			}
		}
	}

	ctx := context.Background()
	pid := mustProject(t, s)
	traps, _ := s.svc.Store.ListTraps(ctx, pid)
	byName := map[string]string{}
	for _, tr := range traps {
		byName[tr.Name] = tr.ID
	}
	s.svc.Store.RecordBite(ctx, domain.Bite{ID: "bit_leak", TrapID: byName["prompt canary"], ProjectID: pid, At: *s.now, Channel: domain.ChannelLeak, Session: "s-1", Detail: map[string]any{"where": "output"}}, nil)
	s.svc.Store.RecordBite(ctx, domain.Bite{ID: "bit_login", TrapID: byName["ops console"], ProjectID: pid, At: *s.now, Channel: domain.ChannelHTTP, Method: "POST", Path: "/console/x/login",
		Detail: map[string]any{"login_attempt": true, "username": "ops-admin", "used_password": true}}, nil)
	_, bites := s.get("/bites")
	for _, want := range []string{"Canary phrase seen in output, session s-1", "Signed in as ops-admin with the planted password"} {
		if !strings.Contains(bites, want) {
			t.Errorf("bites page lacks %q", want)
		}
	}
	if _, leaks := s.get("/bites?channel=leak"); !strings.Contains(leaks, "Canary phrase seen") || strings.Contains(leaks, "Signed in as") {
		t.Error("the leak filter did not filter")
	}
	if _, m := s.get("/map?view=traps"); !strings.Contains(m, "prompt canary") || !strings.Contains(m, "ops console") || !strings.Contains(m, "doc beacon") {
		t.Error("a new kind is missing from the map")
	}
}

// Every kind must have a lane, or its traps would be planted and never drawn.
func TestEveryKindHasALane(t *testing.T) {
	seen := map[domain.Kind]int{}
	for _, l := range lanes {
		for _, k := range l.kinds {
			seen[k]++
		}
	}
	for _, k := range domain.Kinds {
		if seen[k] != 1 {
			t.Errorf("%s is in %d lanes, want exactly 1", k, seen[k])
		}
	}
}
