// Package collector receives bites over HTTP, DNS and tool-call reports and
// records them.
package collector

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devjoinedthechat/antlion/internal/alert"
	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
	"github.com/devjoinedthechat/antlion/internal/token"
)

// ErrUnknownToken means no live trap owns the token.
var ErrUnknownToken = errors.New("unknown token")

// Pipeline turns a touch of a trap into a stored bite and its alerts.
type Pipeline struct {
	Store store.Store
	Log   *slog.Logger
	Now   func() time.Time

	// Rate and Burst bound how many bites one trap may record. A trap under
	// a flood keeps its first bites and drops the rest, so one noisy source
	// cannot flood the database. Defaults: 2 a second, burst 30.
	Rate  float64
	Burst float64
	// AlertEvery is the shortest gap between two alerts for the same trap
	// and source, unless the second one is more serious (see Level). Bites
	// in between are stored without an alert. Default 1m.
	AlertEvery time.Duration
	// MaxAlertsPerTrap caps the alerts one trap sends in one AlertEvery,
	// whatever the source. A caller chooses its own session name, so the
	// per-source rule alone would let it send an alert with every new name.
	// Alerts held back are counted in the next one that goes out. A touch
	// more serious than any alerted in the window still goes out. Default 10.
	MaxAlertsPerTrap int

	mu        sync.Mutex
	buckets   map[string]*bucket
	alerted   map[string]sent
	trapAlert map[string]*trapAlerts
	drops     map[string]*drops
	dropped   atomic.Int64
	recorded  atomic.Int64
}

type bucket struct {
	tokens float64
	last   time.Time
}

// sent is the last alert for one trap and source.
type sent struct {
	at    time.Time
	level int
}

// trapAlerts counts one trap's alerts in the current window.
type trapAlerts struct {
	start      time.Time
	sent       int
	suppressed int
	// level is the most serious touch alerted in this window, -1 for none.
	level int
}

// drops counts one trap's bites lost to the flood limit.
type drops struct {
	total     int64
	sinceLog  int64
	loggedAt  time.Time
	hasLogged bool
}

// Dropped is the number of bites discarded by the rate limit since start.
func (p *Pipeline) Dropped() int64 { return p.dropped.Load() }

// DroppedByTrap is the number of bites the rate limit discarded since start,
// by trap ID. Traps that lost none are absent.
func (p *Pipeline) DroppedByTrap() map[string]int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]int64, len(p.drops))
	for id, d := range p.drops {
		out[id] = d.total
	}
	return out
}

// Recorded is the number of bites stored since start.
func (p *Pipeline) Recorded() int64 { return p.recorded.Load() }

func (p *Pipeline) allow(trapID string, now time.Time) bool {
	rate, burst := p.Rate, p.Burst
	if rate <= 0 {
		rate = 2
	}
	if burst <= 0 {
		burst = 30
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.buckets == nil {
		p.buckets = map[string]*bucket{}
	}
	b := p.buckets[trapID]
	if b == nil {
		b = &bucket{tokens: burst, last: now}
		p.buckets[trapID] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * rate
	if b.tokens > burst {
		b.tokens = burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// noteDrop counts a bite the flood limit discarded and, at most once a
// minute per trap, says so in the log. A drop is otherwise invisible.
func (p *Pipeline) noteDrop(t domain.Trap, now time.Time) {
	p.dropped.Add(1)
	p.mu.Lock()
	if p.drops == nil {
		p.drops = map[string]*drops{}
	}
	d := p.drops[t.ID]
	if d == nil {
		d = &drops{}
		p.drops[t.ID] = d
	}
	d.total++
	d.sinceLog++
	logNow := !d.hasLogged || now.Sub(d.loggedAt) >= time.Minute
	var n, total int64
	if logNow {
		n, total = d.sinceLog, d.total
		d.sinceLog, d.loggedAt, d.hasLogged = 0, now, true
	}
	p.mu.Unlock()
	if logNow {
		p.Log.Warn("flood limit: bites dropped", "trap", t.ID, "name", t.Name, "dropped", n, "dropped_since_start", total)
	}
}

// Level says how serious a bite is. A more serious bite from the same
// source is alerted even inside the quiet minute, so "fetched the sign-in
// page" is never the only alert when the planted password follows.
func Level(b domain.Bite) int {
	switch {
	case b.Channel == domain.ChannelTool, b.Channel == domain.ChannelLeak,
		b.Detail["used_key"] == true, b.Detail["used_password"] == true:
		return 2
	case b.Detail["login_attempt"] == true:
		return 1
	default:
		return 0
	}
}

// shouldAlert decides whether a bite sends an alert. It returns how many
// alerts for the trap were held back since the last one sent.
func (p *Pipeline) shouldAlert(trapID, source string, level int, now time.Time) (ok bool, suppressed int) {
	every := p.AlertEvery
	if every <= 0 {
		every = time.Minute
	}
	ceiling := p.MaxAlertsPerTrap
	if ceiling <= 0 {
		ceiling = 10
	}
	key := trapID + "|" + source
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.alerted == nil {
		p.alerted = map[string]sent{}
		p.trapAlert = map[string]*trapAlerts{}
	}
	if last, ok := p.alerted[key]; ok && now.Sub(last.at) < every && level <= last.level {
		return false, 0
	}
	if len(p.alerted) > 20000 {
		for k, s := range p.alerted {
			if now.Sub(s.at) >= every {
				delete(p.alerted, k)
			}
		}
	}
	// The source counts as alerted even when the ceiling holds the alert
	// back, so one source adds at most one to the held-back count a minute.
	p.alerted[key] = sent{at: now, level: level}

	ta := p.trapAlert[trapID]
	if ta == nil || now.Sub(ta.start) >= every {
		held := 0
		if ta != nil {
			held = ta.suppressed
		}
		ta = &trapAlerts{start: now, suppressed: held, level: -1}
		p.trapAlert[trapID] = ta
	}
	// A touch more serious than any alerted in this window goes out even at
	// the ceiling. Otherwise a visitor could spend the ceiling on fetches
	// and then use the key unannounced. There are three levels, so this adds
	// at most two alerts a window.
	if ta.sent >= ceiling && level <= ta.level {
		ta.suppressed++
		if ta.suppressed == 1 {
			p.Log.Warn("alert limit: holding alerts back", "trap", trapID, "limit_per_window", ceiling, "window", every.String())
		}
		return false, 0
	}
	ta.sent++
	if level > ta.level {
		ta.level = level
	}
	suppressed, ta.suppressed = ta.suppressed, 0
	return true, suppressed
}

// Bite records one touch of the trap that owns tok. The caller fills in what
// it knows about the touch; Bite sets the identifiers, the time and the client
// label. recorded is false when the rate limit dropped the bite.
func (p *Pipeline) Bite(ctx context.Context, tok string, b domain.Bite) (trap domain.Trap, recorded bool, err error) {
	return p.BiteFunc(ctx, tok, func(domain.Trap) domain.Bite { return b })
}

// BiteFunc is Bite for a caller that needs to see the trap before it can
// describe the touch, such as telling a maze page from an ordinary fetch.
// tok may be in any written form. describe is called for every touch of a
// live trap, including one the flood limit then drops, so a caller that
// answers from the description answers the same either way.
func (p *Pipeline) BiteFunc(ctx context.Context, tok string, describe func(domain.Trap) domain.Bite) (trap domain.Trap, recorded bool, err error) {
	tok, ok := token.Parse(tok)
	if !ok {
		return trap, false, ErrUnknownToken
	}
	trap, err = p.Store.TrapByToken(ctx, tok)
	if errors.Is(err, store.ErrNotFound) {
		return trap, false, ErrUnknownToken
	}
	if err != nil {
		return trap, false, err
	}
	if trap.DisabledAt != nil {
		return trap, false, ErrUnknownToken
	}
	b := describe(trap)
	now := p.Now()
	if !p.allow(trap.ID, now) {
		p.noteDrop(trap, now)
		return trap, false, nil
	}

	b.ID = domain.NewID("bit")
	b.TrapID = trap.ID
	b.ProjectID = trap.ProjectID
	b.At = now
	if b.Client == "" && b.Channel != domain.ChannelDNS && b.Channel != domain.ChannelTool && b.Channel != domain.ChannelLeak {
		b.Client = Fingerprint(b.UserAgent)
	}

	var alerts []domain.Alert
	source := b.SourceIP
	if b.Channel == domain.ChannelTool || b.Channel == domain.ChannelLeak {
		source = string(b.Channel) + ":" + b.Session
	}
	if send, suppressed := p.shouldAlert(trap.ID, source, Level(b), now); send {
		sinks, err := p.Store.ListSinks(ctx, trap.ProjectID)
		if err != nil {
			return trap, false, err
		}
		for _, s := range sinks {
			id := domain.NewID("alr")
			payload, err := alert.Build(id, trap, b, suppressed)
			if err != nil {
				return trap, false, err
			}
			alerts = append(alerts, domain.Alert{ID: id, ProjectID: trap.ProjectID, SinkID: s.ID, BiteID: b.ID, Payload: payload, NextAt: now})
		}
	}
	if err := p.Store.RecordBite(ctx, b, alerts); err != nil {
		return trap, false, err
	}
	p.recorded.Add(1)
	p.Log.Info("bite", "trap", trap.ID, "name", trap.Name, "kind", string(trap.Kind), "channel", string(b.Channel), "source", b.SourceIP, "client", b.Client, "alerts", len(alerts))
	return trap, true, nil
}
