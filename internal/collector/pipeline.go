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
	// cannot fill the disk. Defaults: 2 a second, burst 30.
	Rate  float64
	Burst float64
	// AlertEvery is the shortest gap between two alerts for the same trap
	// and source. Bites in between are stored without an alert. Default 1m.
	AlertEvery time.Duration

	mu       sync.Mutex
	buckets  map[string]*bucket
	alerted  map[string]time.Time
	dropped  atomic.Int64
	recorded atomic.Int64
}

type bucket struct {
	tokens float64
	last   time.Time
}

// Dropped is the number of bites discarded by the rate limit since start.
func (p *Pipeline) Dropped() int64 { return p.dropped.Load() }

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

func (p *Pipeline) shouldAlert(trapID, source string, now time.Time) bool {
	every := p.AlertEvery
	if every <= 0 {
		every = time.Minute
	}
	key := trapID + "|" + source
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.alerted == nil {
		p.alerted = map[string]time.Time{}
	}
	if last, ok := p.alerted[key]; ok && now.Sub(last) < every {
		return false
	}
	if len(p.alerted) > 20000 {
		for k, t := range p.alerted {
			if now.Sub(t) >= every {
				delete(p.alerted, k)
			}
		}
	}
	p.alerted[key] = now
	return true
}

// Bite records one touch of the trap that owns tok. The caller fills in what
// it knows about the touch; Bite sets the identifiers, the time and the client
// label. recorded is false when the rate limit dropped the bite.
func (p *Pipeline) Bite(ctx context.Context, tok string, b domain.Bite) (trap domain.Trap, recorded bool, err error) {
	return p.BiteFunc(ctx, tok, func(domain.Trap) domain.Bite { return b })
}

// BiteFunc is Bite for a caller that needs to see the trap before it can
// describe the touch, such as telling a maze page from an ordinary fetch.
// tok may be in any written form.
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
	now := p.Now()
	if !p.allow(trap.ID, now) {
		p.dropped.Add(1)
		return trap, false, nil
	}

	b := describe(trap)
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
	if p.shouldAlert(trap.ID, source, now) {
		sinks, err := p.Store.ListSinks(ctx, trap.ProjectID)
		if err != nil {
			return trap, false, err
		}
		for _, s := range sinks {
			id := domain.NewID("alr")
			payload, err := alert.Build(id, trap, b)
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
