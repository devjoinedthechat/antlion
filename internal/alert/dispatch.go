package alert

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
)

// SignatureHeader carries the webhook signature: "t=<unix>,v1=<hex>".
const SignatureHeader = "X-Antlion-Signature"

// Sign returns the signature header value for body at time now.
func Sign(secret string, body []byte, now time.Time) string {
	ts := strconv.FormatInt(now.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	return "t=" + ts + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

// Verify checks a signature header against body. A receiver should call it
// with a tolerance of a few minutes so a captured request cannot be replayed.
func Verify(secret, header string, body []byte, now time.Time, tolerance time.Duration) error {
	var ts, sig string
	for _, part := range strings.Split(header, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "t":
			ts = v
		case "v1":
			sig = v
		}
	}
	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || sig == "" {
		return errors.New("malformed signature header")
	}
	if d := now.Sub(time.Unix(unix, 0)); d > tolerance || d < -tolerance {
		return errors.New("signature timestamp outside tolerance")
	}
	want := Sign(secret, body, time.Unix(unix, 0))
	if !hmac.Equal([]byte(want), []byte("t="+ts+",v1="+sig)) {
		return errors.New("signature mismatch")
	}
	return nil
}

// NewClient returns the HTTP client alerts are sent with. With blockPrivate
// set it refuses to connect to any address that is not on the public
// internet, so a sink URL cannot be used to reach the server's own network.
// The check runs on the address actually dialled, after the host name was
// resolved, so a public name that resolves to a private address is refused
// too.
func NewClient(blockPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	if blockPrivate {
		dialer.Control = func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if ip, err := netip.ParseAddr(host); err != nil || Blocked(ip) {
				return fmt.Errorf("refusing to send an alert to non-public address %s", host)
			}
			return nil
		}
	}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 5 * time.Second, MaxIdleConns: 16, IdleConnTimeout: time.Minute},
		// A redirect could point somewhere the dial check would also catch,
		// but an alert endpoint has no reason to redirect at all.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Send delivers one payload to one sink.
func Send(ctx context.Context, client *http.Client, sink domain.Sink, payload []byte, now time.Time) error {
	body := payload
	if sink.Kind == domain.SinkSlack {
		var p Payload
		if err := json.Unmarshal(payload, &p); err != nil {
			return fmt.Errorf("decode payload: %w", err)
		}
		var err error
		if body, err = json.Marshal(map[string]string{"text": slackText(p)}); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sink.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "antlion-alerts/1")
	if sink.Kind == domain.SinkWebhook && sink.Secret != "" {
		req.Header.Set(SignatureHeader, Sign(sink.Secret, body, now))
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("sink answered %s", resp.Status)
	}
	return nil
}

// slackText writes an alert as a Slack message. Much of an alert is chosen
// by whoever touched the trap, so every value is escaped the way Slack asks:
// otherwise a session named "<!channel>" would ping a whole channel and a
// "<https://…|Rotate key now>" would show as a link of the visitor's choosing.
func slackText(p Payload) string {
	var sb strings.Builder
	sb.WriteString(":rotating_light: *antlion* " + slackEscape(oneLine(p.Summary)) + "\n")
	fmt.Fprintf(&sb, "• trap: %s (%s)\n", slackCode(p.Trap.Name), slackEscape(oneLine(string(p.Trap.Kind))))
	fmt.Fprintf(&sb, "• when: %s\n", p.Bite.At.UTC().Format(time.RFC3339))
	if p.Bite.UserAgent != "" {
		fmt.Fprintf(&sb, "• user agent: %s\n", slackCode(p.Bite.UserAgent))
	}
	if p.Bite.DNSName != "" {
		fmt.Fprintf(&sb, "• name: %s %s\n", slackCode(p.Bite.DNSName), slackEscape(oneLine(p.Bite.DNSType)))
	}
	if p.Suppressed > 0 {
		fmt.Fprintf(&sb, "• held back: %d earlier alerts for this trap, over the per-trap alert limit\n", p.Suppressed)
	}
	// The note is written by whoever holds the management key, and may
	// mention a person on purpose, so it goes out as written.
	if p.Trap.Note != "" {
		fmt.Fprintf(&sb, "• note: %s\n", p.Trap.Note)
	}
	return sb.String()
}

var slackEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// slackEscape makes text safe to put in a Slack message.
func slackEscape(s string) string { return slackEscaper.Replace(s) }

// slackCode puts a visitor-chosen value in a code span on one line. Slack
// has no way to escape a backtick, so one inside the value would end the span
// early: it is swapped for a plain quote.
func slackCode(s string) string {
	return "`" + slackEscape(strings.ReplaceAll(oneLine(s), "`", "'")) + "`"
}

// Dispatcher drains the alert outbox.
type Dispatcher struct {
	Store       store.Store
	Client      *http.Client
	Log         *slog.Logger
	Now         func() time.Time
	Interval    time.Duration // how often to look for due alerts; default 1s
	MaxAttempts int           // attempts before an alert is given up on; default 12
}

// Backoff is the wait before the next attempt, after attempts failures.
func Backoff(attempts int) time.Duration {
	d := 15 * time.Second
	for i := 1; i < attempts; i++ {
		d *= 2
		if d >= time.Hour {
			return time.Hour
		}
	}
	return d
}

// Run drains the outbox until ctx ends.
func (d *Dispatcher) Run(ctx context.Context) {
	interval := d.Interval
	if interval <= 0 {
		interval = time.Second
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			d.Drain(ctx)
		}
	}
}

// Drain makes one pass over the due alerts and returns how many were delivered.
func (d *Dispatcher) Drain(ctx context.Context) int {
	now := d.Now()
	due, err := d.Store.DueAlerts(ctx, now, 64)
	if err != nil {
		d.Log.Error("read outbox", "err", err)
		return 0
	}
	maxAttempts := d.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 12
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		sent int
	)
	sem := make(chan struct{}, 8)
	for _, a := range due {
		wg.Add(1)
		sem <- struct{}{}
		go func(a domain.Alert) {
			defer wg.Done()
			defer func() { <-sem }()
			sink, err := d.Store.SinkByID(ctx, a.ProjectID, a.SinkID)
			if errors.Is(err, store.ErrNotFound) {
				d.Store.AlertFailed(ctx, a.ID, a.Attempts, now, "sink was removed", true)
				return
			}
			if err == nil {
				err = Send(ctx, d.Client, sink, a.Payload, now)
			}
			if err == nil {
				if err := d.Store.AlertDone(ctx, a.ID, now); err != nil {
					d.Log.Error("mark alert done", "alert", a.ID, "err", err)
				}
				mu.Lock()
				sent++
				mu.Unlock()
				return
			}
			attempts := a.Attempts + 1
			dead := attempts >= maxAttempts
			d.Log.Warn("alert not delivered", "alert", a.ID, "sink", a.SinkID, "attempt", attempts, "gave_up", dead, "err", err)
			if err := d.Store.AlertFailed(ctx, a.ID, attempts, now.Add(Backoff(attempts)), err.Error(), dead); err != nil {
				d.Log.Error("mark alert failed", "alert", a.ID, "err", err)
			}
		}(a)
	}
	wg.Wait()
	return sent
}
