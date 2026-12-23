package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/devjoinedthechat/antlion/internal/api"
	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// TestServeEndToEnd starts the real server and walks the whole path: create a
// trap through the API, touch it over HTTP and DNS, read the bites back, and
// receive the alert.
func TestServeEndToEnd(t *testing.T) {
	db := filepath.Join(t.TempDir(), "a.db")
	st, err := store.OpenSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := api.Bootstrap(context.Background(), st, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	collectorAddr, manageAddr, dnsAddr := freePort(t), freePort(t), freePort(t)
	alerts := make(chan []byte, 8)
	hookAddr := freePort(t)
	hook := &http.Server{Addr: hookAddr, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		alerts <- body
	})}
	go hook.ListenAndServe()
	defer hook.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"serve", "--db", db, "--collector", collectorAddr, "--manage", manageAddr,
			"--public-url", "http://" + collectorAddr, "--dns", dnsAddr, "--dns-zone", "t.antlion.test", "--dns-a", "127.0.0.1"})
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve returned %v on shutdown", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("serve did not stop")
		}
	}()

	c := &client{base: "http://" + manageAddr, key: key, http: &http.Client{Timeout: 5 * time.Second}}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if err := c.call(ctx, "GET", "/v1/traps", nil, nil); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("server never came up: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	if err := c.call(ctx, "POST", "/v1/sinks", map[string]string{"kind": "webhook", "url": "http://" + hookAddr + "/hook"}, nil); err != nil {
		t.Fatal(err)
	}
	var rec, name trapResult
	if err := c.call(ctx, "POST", "/v1/traps", map[string]any{"kind": "honey-record", "name": "ledger key"}, &rec); err != nil {
		t.Fatal(err)
	}
	if err := c.call(ctx, "POST", "/v1/traps", map[string]any{"kind": "dns", "name": "replica"}, &name); err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest("GET", rec.Artifact.Parts["endpoint"]+"/invoices", nil)
	req.Header.Set("Authorization", "Bearer "+rec.Artifact.Parts["key"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("honey record answered %d", resp.StatusCode)
	}

	m := new(dns.Msg)
	m.SetQuestion(trap.Host(name.Trap, trap.Endpoints{DNSZones: []string{"t.antlion.test."}})+".", dns.TypeA)
	in, _, err := new(dns.Client).Exchange(m, dnsAddr)
	if err != nil || len(in.Answer) != 1 {
		t.Fatalf("dns: %v %v", in, err)
	}

	var bites struct {
		Bites []domain.Bite `json:"bites"`
	}
	if err := c.call(ctx, "GET", "/v1/bites", nil, &bites); err != nil {
		t.Fatal(err)
	}
	if len(bites.Bites) != 2 {
		t.Fatalf("bites = %d, want 2: %+v", len(bites.Bites), bites.Bites)
	}

	got := map[string]bool{}
	for len(got) < 2 {
		select {
		case body := <-alerts:
			var p struct {
				Summary string `json:"summary"`
			}
			json.Unmarshal(body, &p)
			got[p.Summary] = true
		case <-time.After(10 * time.Second):
			t.Fatalf("alerts received: %v, want 2", got)
		}
	}
	var sawKey, sawDNS bool
	for s := range got {
		sawKey = sawKey || strings.Contains(s, `The fake key of trap "ledger key" was used`)
		sawDNS = sawDNS || strings.Contains(s, `Trap "replica" was looked up over DNS`)
	}
	if !sawKey || !sawDNS {
		t.Fatalf("alert summaries: %v", got)
	}

	// The management API must not be reachable on the public listener.
	resp, err = http.Get("http://" + collectorAddr + "/v1/traps")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("the collector serves /v1: %d", resp.StatusCode)
	}
}

func TestServeRejectsBadFlags(t *testing.T) {
	db := filepath.Join(t.TempDir(), "a.db")
	cases := map[string][]string{
		"dns without zone":  {"--dns", "127.0.0.1:0"},
		"zone without dns":  {"--dns-zone", "t.example.test"},
		"bad public url":    {"--public-url", "ftp://x"},
		"bad proxy network": {"--trusted-proxies", "10.0.0.0/99"},
		"bad dns-a":         {"--dns", "127.0.0.1:0", "--dns-zone", "t.example.test", "--dns-a", "not-an-ip"},
		"negative bites":    {"--max-bites-per-trap", "-1"},
		"no alerts at all":  {"--max-alerts-per-trap", "0"},
		"health not a path": {"--collector-health-path", "healthz"},
	}
	for name, flags := range cases {
		args := append([]string{"serve", "--db", db, "--collector", "127.0.0.1:0", "--manage", "127.0.0.1:0"}, flags...)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := run(ctx, args)
		cancel()
		if err == nil {
			t.Errorf("%s: serve started", name)
		}
	}
}

func TestUnknownCommand(t *testing.T) {
	if err := run(context.Background(), []string{"nope"}); err == nil || !strings.Contains(fmt.Sprint(err), "unknown command") {
		t.Fatalf("err = %v", err)
	}
	if err := run(context.Background(), nil); err == nil {
		t.Fatal("no command accepted")
	}
}
