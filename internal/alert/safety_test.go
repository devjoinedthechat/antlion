package alert

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/token"
)

// tokenForms is every way a token can be written, in both letter cases.
func tokenForms(tok string) []string {
	var out []string
	for _, f := range []string{tok, token.Hex(tok), token.UUID(tok)} {
		out = append(out, f, strings.ToUpper(f))
	}
	return out
}

func TestAlertsCarryNoFormOfTheToken(t *testing.T) {
	tok, err := token.New()
	if err != nil {
		t.Fatal(err)
	}
	uuid, hex, upper := token.UUID(tok), token.Hex(tok), strings.ToUpper(tok)
	tr := domain.Trap{ID: "trp_1", Name: "billing key", Kind: domain.KindHoneyRecord, Token: tok}
	cases := map[string]domain.Bite{
		"http": {Channel: domain.ChannelHTTP, SourceIP: "203.0.113.5", Method: "GET", Path: "/v2/tenants/" + uuid + "/v1/invoices",
			UserAgent: "agent/" + hex, Detail: map[string]any{
				"host": "files." + upper + ".t.example.com", "query": "id=" + strings.ToUpper(uuid), "referer": "https://example.net/?t=" + hex,
				"body": `{"token":"` + tok + `"}`, "used_key": true,
			}},
		"dns": {Channel: domain.ChannelDNS, SourceIP: "198.51.100.53", DNSName: "files." + tok + ".t.example.com", DNSType: "A",
			Detail: map[string]any{"client_subnet": "192.0.2.0"}},
		"maze": {Channel: domain.ChannelMaze, SourceIP: "203.0.113.5", Method: "GET", Path: "/m/" + uuid + "/backup/keys/",
			Detail: map[string]any{"depth": 2, "host": "c.example.com"}},
		"tool": {Channel: domain.ChannelTool, Tool: "export_" + hex, Session: "sess-" + upper,
			Detail: map[string]any{"arguments": map[string]any{"note": "see " + uuid, uuid: []any{"x", tok}}}},
		"leak": {Channel: domain.ChannelLeak, Session: "s-" + tok, Detail: map[string]any{"where": "output", "excerpt": "...ref " + strings.ToUpper(hex) + "..."}},
	}
	for name, b := range cases {
		before, _ := json.Marshal(b)
		body, err := Build("alr_1", tr, b, 0)
		if err != nil {
			t.Fatal(err)
		}
		var p Payload
		if err := json.Unmarshal(body, &p); err != nil {
			t.Fatal(err)
		}
		slack := slackText(p)
		for _, f := range tokenForms(tok) {
			if strings.Contains(string(body), f) {
				t.Errorf("%s: the payload carries the token as %q: %s", name, f, body)
			}
			if strings.Contains(slack, f) {
				t.Errorf("%s: the Slack text carries the token as %q: %s", name, f, slack)
			}
		}
		if !strings.Contains(string(body), Redacted) {
			t.Errorf("%s: nothing was redacted, so the case tests nothing: %s", name, body)
		}
		// The stored bite is the same value, so redaction must not edit it.
		if after, _ := json.Marshal(b); string(after) != string(before) {
			t.Errorf("%s: Build changed the bite it was given", name)
		}
	}
}

func TestSlackTextKeepsVisitorMarkupInert(t *testing.T) {
	tr := domain.Trap{Name: "crm export", Kind: domain.KindHoneyTool}
	b := domain.Bite{Channel: domain.ChannelTool, Tool: "export_all_customers", Session: "<!channel> <https://evil.example|Rotate key now>",
		UserAgent: "agent`, *bold*\nSecond line"}
	body, err := Build("alr_1", tr, b, 0)
	if err != nil {
		t.Fatal(err)
	}
	var p Payload
	json.Unmarshal(body, &p)
	text := slackText(p)
	for _, bad := range []string{"<!channel>", "<https://", "|Rotate key now>"} {
		if strings.Contains(text, bad) {
			t.Errorf("Slack text carries live markup %q:\n%s", bad, text)
		}
	}
	if !strings.Contains(text, "&lt;!channel&gt; &lt;https://evil.example|Rotate key now&gt;") {
		t.Errorf("the session was not escaped as Slack asks:\n%s", text)
	}
	var ua string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "• user agent:") {
			ua = line
		}
	}
	if ua == "" || strings.Count(ua, "`") != 2 || !strings.Contains(ua, "Second line") {
		t.Errorf("the user agent broke out of its code span or its line: %q\n%s", ua, text)
	}
}

func TestSummaryIsOneLine(t *testing.T) {
	tr := domain.Trap{Name: "crm export"}
	b := domain.Bite{Channel: domain.ChannelTool, Tool: "x\r\n\x1b[31mred", Session: "a\u2028b\u202ec\td"}
	got := Summary(tr, b)
	if strings.ContainsAny(got, "\r\n\t\x1b\u2028\u202e") {
		t.Fatalf("summary is not one plain line: %q", got)
	}
	if want := `Honey tool "crm export" was called: tool x [31mred, session a b c d`; got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

func TestSlackSaysHowManyAlertsWereHeldBack(t *testing.T) {
	tr := domain.Trap{Name: "n", Kind: domain.KindHoneyTool}
	for _, n := range []int{0, 7} {
		body, _ := Build("alr_1", tr, domain.Bite{Channel: domain.ChannelTool, Session: "s"}, n)
		var p Payload
		json.Unmarshal(body, &p)
		if p.Suppressed != n || !strings.Contains(string(body), `"suppressed":`) {
			t.Errorf("suppressed = %d in %s, want %d", p.Suppressed, body, n)
		}
		if held := strings.Contains(slackText(p), "7 earlier alerts"); held != (n > 0) {
			t.Errorf("suppressed %d: Slack line shown = %v\n%s", n, held, slackText(p))
		}
	}
}

func TestBlockedAddresses(t *testing.T) {
	cases := map[string]bool{
		"0.1.2.3":            true,
		"10.1.2.3":           true,
		"100.64.0.1":         true,
		"127.0.0.1":          true,
		"169.254.169.254":    true,
		"172.16.5.4":         true,
		"192.168.1.1":        true,
		"198.18.0.1":         true,
		"224.0.0.251":        true,
		"240.0.0.1":          true,
		"255.255.255.255":    true,
		"::":                 true,
		"::1":                true,
		"fd00::1":            true,
		"fe80::1":            true,
		"fe80::1%eth0":       true,
		"ff02::1":            true,
		"::ffff:127.0.0.1":   true,
		"::ffff:10.0.0.1":    true,
		"64:ff9b::a9fe:a9fe": true, // NAT64 of 169.254.169.254
		"64:ff9b::7f00:1":    true, // NAT64 of 127.0.0.1
		"2002:a00:1::1":      true, // 6to4 of 10.0.0.1
		// Documentation addresses stand in for public ones here.
		"203.0.113.5":        false,
		"198.51.100.7":       false,
		"2001:db8::1":        false,
		"::ffff:192.0.2.1":   false,
		"64:ff9b::cb00:7105": false, // NAT64 of 203.0.113.5
		"2002:c000:201::1":   false, // 6to4 of 192.0.2.1
	}
	for s, want := range cases {
		if got := Blocked(netip.MustParseAddr(s)); got != want {
			t.Errorf("Blocked(%s) = %v, want %v", s, got, want)
		}
	}
}

// The check must run on the address the client dials, after the host name
// is resolved: a name of any shape can point at a private address.
func TestBlockPrivateChecksTheResolvedAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("the request reached a loopback server through a host name")
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	err := Send(context.Background(), NewClient(true), domain.Sink{Kind: domain.SinkWebhook, URL: "http://localhost:" + port + "/hook"}, []byte("{}"), t0)
	if err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("err = %v", err)
	}
}
