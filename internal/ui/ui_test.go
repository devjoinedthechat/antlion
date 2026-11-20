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
	for _, path := range []string{"/", "/bites", "/traps/new", "/sinks", "/traps/trp_x"} {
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
