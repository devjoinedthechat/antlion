package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/devjoinedthechat/antlion/internal/api"
	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
)

func TestKeyRotate(t *testing.T) {
	db := filepath.Join(t.TempDir(), "a.db")
	st, err := store.OpenSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	old, _, err := api.Bootstrap(ctx, st, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := keyRotate(ctx, []string{"--db", db}, &out); err != nil {
		t.Fatal(err)
	}
	fresh := regexp.MustCompile(`al_[0-9a-f]{40}`).FindString(out.String())
	if fresh == "" || fresh == old {
		t.Fatalf("no new key printed: %q", out.String())
	}
	if _, err := st.ProjectByKeyHash(ctx, api.HashKey(old)); err != store.ErrNotFound {
		t.Fatalf("the old key still finds the project: %v", err)
	}
	if _, err := st.ProjectByKeyHash(ctx, api.HashKey(fresh)); err != nil {
		t.Fatalf("the printed key does not work: %v", err)
	}
	st.Close()

	missing := filepath.Join(t.TempDir(), "none.db")
	if err := keyRotate(ctx, []string{"--db", missing}, io.Discard); err == nil {
		t.Fatal("rotate on a missing database succeeded")
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("rotate created an empty database")
	}
	if err := run(ctx, []string{"key"}); err == nil {
		t.Fatal("key without a subcommand succeeded")
	}
}

func TestKeepTidyPrunesAtStart(t *testing.T) {
	st, err := store.OpenSQLite(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now := time.Now().UTC()
	st.CreateProject(ctx, domain.Project{ID: "prj_1", Name: "d", KeyHash: "h", CreatedAt: now})
	st.CreateTrap(ctx, domain.Trap{ID: "trp_1", ProjectID: "prj_1", Token: "abcdefghijklmnopqrstuvwxyz", Kind: domain.KindDNS, Name: "n", CreatedAt: now})
	for i := 0; i < 12; i++ {
		st.RecordBite(ctx, domain.Bite{ID: domain.NewID("bit"), TrapID: "trp_1", ProjectID: "prj_1", At: now.Add(time.Duration(i) * time.Millisecond), Channel: domain.ChannelDNS}, nil)
	}
	go keepTidy(ctx, st, store.Retention{MaxBitesPerTrap: 4}, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Now)
	deadline := time.Now().Add(5 * time.Second)
	for {
		bites, _ := st.ListBites(ctx, "prj_1", store.BiteFilter{Limit: 100})
		if len(bites) == 4 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d bites left after start, want 4", len(bites))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestFirstKeyGoesOnlyToATerminal(t *testing.T) {
	const key = "al_0000000000000000000000000000000000000000"
	if msg := firstKeyMessage(key, "127.0.0.1:8081", "antlion.db", true); !strings.Contains(msg, key) {
		t.Fatalf("a terminal was not shown the key: %q", msg)
	}
	msg := firstKeyMessage(key, "127.0.0.1:8081", "/var/lib/antlion/antlion.db", false)
	if strings.Contains(msg, key) || !strings.Contains(msg, "antlion key rotate --db /var/lib/antlion/antlion.db") {
		t.Fatalf("a log was given the key, or no way to get one: %q", msg)
	}
}

// Health is checked on the management listener. The collector answers
// /healthz like any other missing page unless a path was chosen for it.
func TestServeHealth(t *testing.T) {
	db := filepath.Join(t.TempDir(), "a.db")
	collectorAddr, manageAddr := freePort(t), freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"serve", "--db", db, "--collector", collectorAddr, "--manage", manageAddr,
			"--public-url", "http://" + collectorAddr, "--collector-health-path", "/lb-check-7f2"})
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("serve did not stop")
		}
	}()
	get := func(u string) (int, string) {
		resp, err := http.Get(u)
		if err != nil {
			return 0, err.Error()
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if code, _ := get("http://" + manageAddr + "/healthz"); code == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the management listener never answered /healthz")
		}
		time.Sleep(50 * time.Millisecond)
	}
	missingCode, missing := get("http://" + collectorAddr + "/nothing-here")
	if code, body := get("http://" + collectorAddr + "/healthz"); code != missingCode || body != missing {
		t.Fatalf("the collector's /healthz answered %d %q, unlike a missing page", code, body)
	}
	if code, body := get("http://" + collectorAddr + "/lb-check-7f2"); code != 200 || body != "ok\n" {
		t.Fatalf("the chosen collector health path answered %d %q", code, body)
	}
}
