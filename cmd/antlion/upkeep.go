package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/devjoinedthechat/antlion/internal/store"
)

// pruneEvery is how often serve applies the retention limits.
const pruneEvery = 5 * time.Minute

// keepTidy applies the retention limits once now and then every interval
// until ctx ends. A trap that keeps being touched would otherwise grow the
// database for ever.
func keepTidy(ctx context.Context, st store.Store, r store.Retention, every time.Duration, log *slog.Logger, now func() time.Time) {
	if r.MaxBitesPerTrap <= 0 && r.KeepAlerts <= 0 {
		return
	}
	prune := func() {
		n, err := st.Prune(ctx, r, now())
		if err != nil && ctx.Err() == nil {
			log.Error("prune", "err", err)
		}
		if n.Bites > 0 || n.Alerts > 0 {
			log.Info("pruned", "bites", n.Bites, "alerts", n.Alerts)
		}
	}
	prune()
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			prune()
		}
	}
}

// health answers a health check on the management listener: "ok" when the
// database answers, 503 when it does not.
func health(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := st.CountProjects(r.Context()); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "ok\n")
	}
}

// envInt is env for a number flag.
func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return v
	}
	return def
}

// isTerminal reports whether f is an interactive terminal rather than a
// file, a pipe or a service manager's log.
func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// firstKeyMessage is what the first start says about the new API key. The
// key goes only to a terminal: under a service manager stderr is a log that
// is kept and often shipped elsewhere, and a key there would outlive the
// moment it was meant for.
func firstKeyMessage(key, manageAddr, db string, terminal bool) string {
	if terminal {
		return fmt.Sprintf("\n  First start. Your API key, shown this once:\n\n      %s\n\n  Sign in at http://%s and set ANTLION_KEY for the command line.\n\n", key, manageAddr)
	}
	return fmt.Sprintf("First start. The API key is not written to a log. Run \"antlion key rotate --db %s\" to get one.\n", db)
}
