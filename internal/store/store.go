// Package store persists projects, traps, bites, sinks and the alert outbox.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("not found")

// BiteFilter narrows ListBites.
type BiteFilter struct {
	TrapID  string
	Channel domain.Channel // empty means every channel
	Before  time.Time      // zero means now
	Since   time.Time      // zero means the beginning
	Limit   int            // zero means 100; at most 10000
}

// Store is everything antlion needs from its database.
type Store interface {
	CreateProject(ctx context.Context, p domain.Project) error
	ProjectByKeyHash(ctx context.Context, keyHash string) (domain.Project, error)
	ProjectByID(ctx context.Context, id string) (domain.Project, error)
	CountProjects(ctx context.Context) (int, error)

	CreateTrap(ctx context.Context, t domain.Trap) error
	TrapByToken(ctx context.Context, token string) (domain.Trap, error)
	TrapByID(ctx context.Context, projectID, id string) (domain.Trap, error)
	ListTraps(ctx context.Context, projectID string) ([]domain.TrapSummary, error)
	DisableTrap(ctx context.Context, projectID, id string, at time.Time) error

	// RecordBite stores a bite and the alerts it owes in one transaction, so
	// a bite can never be saved without its alerts or the other way round.
	RecordBite(ctx context.Context, b domain.Bite, alerts []domain.Alert) error
	ListBites(ctx context.Context, projectID string, f BiteFilter) ([]domain.Bite, error)
	// BiteHistogram counts bites per bucket from since onwards. The keys
	// are bucket start times; empty buckets are absent.
	BiteHistogram(ctx context.Context, projectID string, since time.Time, bucket time.Duration) (map[time.Time]int, error)

	CreateSink(ctx context.Context, s domain.Sink) error
	ListSinks(ctx context.Context, projectID string) ([]domain.Sink, error)
	SinkByID(ctx context.Context, projectID, id string) (domain.Sink, error)
	DeleteSink(ctx context.Context, projectID, id string) error

	DueAlerts(ctx context.Context, now time.Time, limit int) ([]domain.Alert, error)
	AlertDone(ctx context.Context, id string, at time.Time) error
	AlertFailed(ctx context.Context, id string, attempts int, nextAt time.Time, lastErr string, dead bool) error

	// Meta is a small key-value area for server state such as the cookie key.
	Meta(ctx context.Context, key string) (string, error)
	SetMeta(ctx context.Context, key, value string) error

	Close() error
}
