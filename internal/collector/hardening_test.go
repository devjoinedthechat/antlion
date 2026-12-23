package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devjoinedthechat/antlion/internal/alert"
	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/token"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

// payloads returns the queued alerts' payloads, oldest first.
func (f *fixture) payloads() []alert.Payload {
	f.t.Helper()
	due, err := f.store.DueAlerts(context.Background(), f.now.Add(24*time.Hour), 1000)
	if err != nil {
		f.t.Fatal(err)
	}
	out := make([]alert.Payload, len(due))
	for i, a := range due {
		if err := json.Unmarshal(a.Payload, &out[i]); err != nil {
			f.t.Fatal(err)
		}
	}
	return out
}

func TestEveryChannelAlertsWithoutTheToken(t *testing.T) {
	cases := map[string]func(f *fixture) domain.Trap{
		"http": func(f *fixture) domain.Trap {
			tr := f.trap(domain.KindInstruction)
			req := httptest.NewRequest("GET", "/docs/"+token.UUID(tr.Token)+"/verify?ref="+token.Hex(tr.Token), nil)
			req.Host = "files." + strings.ToUpper(tr.Token) + ".t.example.test"
			req.Header.Set("Referer", "https://example.net/p/"+tr.Token)
			f.do(req)
			return tr
		},
		"dns": func(f *fixture) domain.Trap {
			tr := f.trap(domain.KindDNS)
			f.pipe.Bite(context.Background(), tr.Token, domain.Bite{Channel: domain.ChannelDNS, DNSName: "files." + tr.Token + ".t.example.test", DNSType: "A", SourceIP: "198.51.100.53"})
			return tr
		},
		"maze": func(f *fixture) domain.Trap {
			tr := f.trap(domain.KindMaze)
			f.do(httptest.NewRequest("GET", "/m/"+token.UUID(tr.Token)+"/backup/keys/", nil))
			return tr
		},
		"tool": func(f *fixture) domain.Trap {
			tr := f.trap(domain.KindHoneyTool)
			body := `{"channel":"tool","tool":"export_all_customers","session":"s-` + tr.Token + `","arguments":{"url":"` + token.UUID(tr.Token) + `"}}`
			req := httptest.NewRequest("POST", "/t/"+tr.Token, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			f.do(req)
			return tr
		},
		"leak": func(f *fixture) domain.Trap {
			tr := f.trap(domain.KindCanary)
			body := `{"channel":"leak","where":"output","session":"s-1","excerpt":"...` + strings.ToUpper(token.Hex(tr.Token)) + `..."}`
			req := httptest.NewRequest("POST", "/t/"+token.UUID(tr.Token), strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			f.do(req)
			return tr
		},
	}
	for name, touch := range cases {
		f := newFixture(t)
		f.sink()
		tr := touch(f)
		due, err := f.store.DueAlerts(context.Background(), f.now.Add(time.Hour), 10)
		if err != nil || len(due) != 1 {
			t.Fatalf("%s: %d alerts queued (%v)", name, len(due), err)
		}
		lower := strings.ToLower(string(due[0].Payload))
		for _, form := range []string{tr.Token, token.Hex(tr.Token), token.UUID(tr.Token)} {
			if strings.Contains(lower, form) {
				t.Errorf("%s: the alert carries the token as %s: %s", name, form, due[0].Payload)
			}
		}
		// The dashboard keeps the whole record.
		stored, _ := json.Marshal(f.bites(tr.ID))
		if !strings.Contains(strings.ToLower(string(stored)), tr.Token) && !strings.Contains(strings.ToLower(string(stored)), token.UUID(tr.Token)) {
			t.Errorf("%s: the stored bite lost the token too: %s", name, stored)
		}
	}
}

func TestAMoreSeriousBiteAlertsInsideTheQuietMinute(t *testing.T) {
	f := newFixture(t)
	f.sink()
	login := f.trap(domain.KindLogin)
	art, _ := trap.Render(login, f.ep)
	get := httptest.NewRequest("GET", art.Parts["login_url"], nil)
	get.RemoteAddr = "203.0.113.4:5000"
	f.do(get)
	f.do(get) // the same fetch again: still quiet
	if n := f.due(); n != 1 {
		t.Fatalf("two fetches queued %d alerts, want 1", n)
	}
	f.now = f.now.Add(10 * time.Second)
	post := httptest.NewRequest("POST", art.Parts["login_url"], strings.NewReader(url.Values{"username": {art.Parts["username"]}, "password": {art.Parts["password"]}}.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.RemoteAddr = "203.0.113.4:5001"
	f.do(post)
	p := f.payloads()
	if len(p) != 2 || !strings.Contains(p[1].Summary, "the planted password was used") {
		t.Fatalf("fetch then planted password: %d alerts, last %+v", len(p), p[len(p)-1].Summary)
	}

	// A fetch and then the fake key, from one source inside a minute.
	rec := f.trap(domain.KindHoneyRecord)
	recArt, _ := trap.Render(rec, f.ep)
	fetch := httptest.NewRequest("GET", recArt.Parts["endpoint"], nil)
	fetch.RemoteAddr = "203.0.113.4:5002"
	f.do(fetch)
	used := httptest.NewRequest("GET", recArt.Parts["endpoint"]+"/invoices", nil)
	used.Header.Set("Authorization", "Bearer "+recArt.Parts["key"])
	used.RemoteAddr = "203.0.113.4:5003"
	f.do(used)
	f.do(used) // the same level again: quiet
	p = f.payloads()
	if len(p) != 4 || !strings.Contains(p[3].Summary, "fake key") {
		t.Fatalf("fetch then fake key: %d alerts in all, want 4", len(p))
	}
}

func TestAlertCeilingPerTrapCountsWhatItHolds(t *testing.T) {
	f := newFixture(t)
	f.sink()
	tr := f.trap(domain.KindHoneyTool)
	quiet := f.trap(domain.KindHoneyTool)
	ctx := context.Background()
	call := func(id domain.Trap, session string) {
		f.pipe.Bite(ctx, id.Token, domain.Bite{Channel: domain.ChannelTool, Tool: "x", Session: session})
	}
	// A caller picks a new session name for every call.
	for i := 0; i < 25; i++ {
		call(tr, "s-"+string(rune('a'+i)))
	}
	if n := f.due(); n != 10 {
		t.Fatalf("25 sessions in a minute queued %d alerts, want the ceiling of 10", n)
	}
	call(quiet, "s-a")
	if n := f.due(); n != 11 {
		t.Fatal("one trap's ceiling held back another trap's alert")
	}
	f.now = f.now.Add(61 * time.Second)
	call(tr, "s-next")
	p := f.payloads()
	last := p[len(p)-1]
	if last.Suppressed != 15 {
		t.Fatalf("the next alert says %d were held back, want 15", last.Suppressed)
	}
	f.now = f.now.Add(time.Second)
	call(tr, "s-after")
	if p := f.payloads(); p[len(p)-1].Suppressed != 0 {
		t.Fatalf("the held-back count was reported twice: %d", p[len(p)-1].Suppressed)
	}
	if n := len(f.bites(tr.ID)); n != 27 {
		t.Fatalf("the ceiling must not drop bites: %d of 27 stored", n)
	}
}

// A visitor with many addresses could fill the ceiling with plain fetches
// and then use the key with no alert. The more serious touch must go out.
func TestTheCeilingNeverHidesAMoreSeriousTouch(t *testing.T) {
	f := newFixture(t)
	f.sink()
	rec := f.trap(domain.KindHoneyRecord)
	art, _ := trap.Render(rec, f.ep)
	fetch := func(ip string) {
		req := httptest.NewRequest("GET", art.Parts["endpoint"], nil)
		req.RemoteAddr = ip + ":5000"
		f.do(req)
	}
	use := func(ip string) {
		req := httptest.NewRequest("GET", art.Parts["endpoint"]+"/invoices", nil)
		req.Header.Set("Authorization", "Bearer "+art.Parts["key"])
		req.RemoteAddr = ip + ":5000"
		f.do(req)
	}
	for i := 0; i < 12; i++ {
		fetch("203.0.113." + string(rune('1'+i%9)) + string(rune('0'+i/9)))
	}
	if n := f.due(); n != 10 {
		t.Fatalf("12 fetches from 12 addresses queued %d alerts, want the ceiling of 10", n)
	}
	use("198.51.100.7")
	p := f.payloads()
	if len(p) != 11 || !strings.Contains(p[10].Summary, "fake key") {
		t.Fatalf("the fake key was used at the ceiling: %d alerts, last %q", len(p), p[len(p)-1].Summary)
	}
	if p[10].Suppressed != 2 {
		t.Fatalf("the alert says %d were held back, want 2", p[10].Suppressed)
	}
	// The same level again is held: the exception cannot be used to flood.
	use("198.51.100.8")
	use("198.51.100.9")
	if n := f.due(); n != 11 {
		t.Fatalf("more key uses at the ceiling queued %d alerts, want 11", n)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestDropsAreCountedPerTrapAndLoggedOnceAMinute(t *testing.T) {
	f := newFixture(t)
	var logs lockedBuffer
	f.pipe.Log = slog.New(slog.NewTextHandler(&logs, nil))
	f.pipe.Rate, f.pipe.Burst = 1, 5
	tr := f.trap(domain.KindInstruction)
	other := f.trap(domain.KindInstruction)
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		f.pipe.Bite(ctx, tr.Token, domain.Bite{Channel: domain.ChannelHTTP})
	}
	f.pipe.Bite(ctx, other.Token, domain.Bite{Channel: domain.ChannelHTTP})
	by := f.pipe.DroppedByTrap()
	if by[tr.ID] != 15 || by[other.ID] != 0 || len(by) != 1 {
		t.Fatalf("dropped by trap = %v, want 15 for the flooded trap only", by)
	}
	if n := strings.Count(logs.String(), "flood limit"); n != 1 {
		t.Fatalf("%d flood-limit log lines in one minute, want 1:\n%s", n, logs.String())
	}
	f.now = f.now.Add(61 * time.Second)
	for i := 0; i < 80; i++ {
		f.pipe.Bite(ctx, tr.Token, domain.Bite{Channel: domain.ChannelHTTP})
	}
	if n := strings.Count(logs.String(), "flood limit"); n != 2 {
		t.Fatalf("%d flood-limit log lines after a second minute of drops, want 2", n)
	}
}

// A visitor must not be able to see the flood limit start: a touch that is
// dropped gets the answer a recorded one gets.
func TestAFloodLimitedRequestGetsTheSameAnswer(t *testing.T) {
	f := newFixture(t)
	login := f.trap(domain.KindLogin)
	record := f.trap(domain.KindHoneyRecord)
	tool := f.trap(domain.KindHoneyTool)
	loginArt, _ := trap.Render(login, f.ep)
	recordArt, _ := trap.Render(record, f.ep)
	toolArt, _ := trap.Render(tool, f.ep)
	cases := map[string]func() *http.Request{
		"honey-login page": func() *http.Request { return httptest.NewRequest("GET", loginArt.Parts["login_url"], nil) },
		"honey-login post": func() *http.Request {
			r := httptest.NewRequest("POST", loginArt.Parts["login_url"], strings.NewReader("username=root&password=guess"))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			return r
		},
		"honey-record": func() *http.Request {
			r := httptest.NewRequest("GET", recordArt.Parts["endpoint"]+"/invoices", nil)
			r.Header.Set("Authorization", "Bearer "+recordArt.Parts["key"])
			return r
		},
		"honey-tool report": func() *http.Request {
			r := httptest.NewRequest("POST", toolArt.Parts["url"], strings.NewReader(`{"channel":"tool","tool":"x","session":"s"}`))
			r.Header.Set("Content-Type", "application/json")
			return r
		},
	}
	for name, req := range cases {
		first := f.do(req())
		for i := 1; i < 40; i++ {
			rec := f.do(req())
			if rec.Code != first.Code || rec.Body.String() != first.Body.String() || rec.Header().Get("Content-Type") != first.Header().Get("Content-Type") {
				t.Fatalf("%s: request %d answered %d %q, the first %d %q", name, i+1, rec.Code, rec.Body.String(), first.Code, first.Body.String())
			}
		}
	}
	if f.pipe.Dropped() == 0 {
		t.Fatal("no request was over the flood limit, so this test tested nothing")
	}
}

func TestKubeconfigTokenCountsAsTheFakeKey(t *testing.T) {
	f := newFixture(t)
	tr := f.trap(domain.KindHoneyRecord)
	art, _ := trap.Render(tr, f.ep)
	var kubeToken string
	for _, line := range strings.Split(art.Parts["kubeconfig"], "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "token: "); ok {
			kubeToken = v
		}
	}
	if kubeToken == "" || kubeToken == art.Parts["key"] {
		t.Fatalf("no kubeconfig token of its own: %q", art.Parts["kubeconfig"])
	}
	req := httptest.NewRequest("GET", art.Parts["url"]+"/api/v1/namespaces", nil)
	req.Header.Set("Authorization", "Bearer "+kubeToken)
	f.do(req)
	if b := f.bites(tr.ID)[0]; b.Detail["used_key"] != true {
		t.Fatalf("the kubeconfig token was not recognised as the fake key: %+v", b.Detail)
	}
}

func TestHealthzIsJustAnotherMissingPage(t *testing.T) {
	f := newFixture(t)
	missing := f.do(httptest.NewRequest("GET", "/nothing-here", nil))
	rec := f.do(httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != missing.Code || rec.Body.String() != missing.Body.String() {
		t.Fatalf("/healthz answered %d %q, unlike any other missing page", rec.Code, rec.Body.String())
	}

	f.http.HealthPath = "/lb-check-7f2"
	if rec := f.do(httptest.NewRequest("GET", "/lb-check-7f2", nil)); rec.Code != 200 || rec.Body.String() != "ok\n" {
		t.Fatalf("the chosen health path answered %d %q", rec.Code, rec.Body.String())
	}
	if rec := f.do(httptest.NewRequest("GET", "/healthz", nil)); rec.Code != missing.Code {
		t.Fatalf("/healthz answered %d with a different health path set", rec.Code)
	}
	tr := f.trap(domain.KindInstruction)
	if rec := f.do(httptest.NewRequest("GET", "/t/"+tr.Token, nil)); rec.Code != 200 || len(f.bites(tr.ID)) != 1 {
		t.Fatal("a health path stopped traps from working")
	}
}

func TestPasswordsInTheAddressAreNotStored(t *testing.T) {
	f := newFixture(t)
	tr := f.trap(domain.KindLogin)
	art, _ := trap.Render(tr, f.ep)
	req := httptest.NewRequest("GET", art.Parts["login_url"]+"?username=root&password=typed-secret-1&PWD=typed-secret-2&pass%77d=typed-secret-3&next=%2Fhome", nil)
	req.Header.Set("Referer", "https://example.net/login?user=root&pass=typed-secret-4#top")
	f.do(req)
	b := f.bites(tr.ID)[0]
	all, _ := json.Marshal(b)
	if strings.Contains(string(all), "typed-secret") {
		t.Fatalf("a typed password was stored: %s", all)
	}
	if b.Detail["query"] != "username=root&password=[removed]&PWD=[removed]&pass%77d=[removed]&next=%2Fhome" {
		t.Fatalf("query = %q", b.Detail["query"])
	}
	if b.Detail["referer"] != "https://example.net/login?user=root&pass=[removed]#top" {
		t.Fatalf("referer = %q", b.Detail["referer"])
	}
}
