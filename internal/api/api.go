// Package api is the management API: creating traps, reading bites and
// configuring alert sinks. It is served on its own listener, never on the
// public address the bait points at.
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/devjoinedthechat/antlion/internal/alert"
	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/store"
	"github.com/devjoinedthechat/antlion/internal/token"
	"github.com/devjoinedthechat/antlion/internal/trap"
)

// NewKey returns a fresh API key. It carries 160 random bits, which is why a
// plain SHA-256 is enough to store it: there is nothing to brute-force.
func NewKey() string {
	var b [20]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("antlion: no entropy: " + err.Error())
	}
	return "al_" + hex.EncodeToString(b[:])
}

// HashKey is how an API key is stored and looked up.
func HashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// Bootstrap creates the first project when the database has none and returns
// its key. The key is shown once and cannot be recovered afterwards.
func Bootstrap(ctx context.Context, s store.Store, now time.Time) (key string, created bool, err error) {
	n, err := s.CountProjects(ctx)
	if err != nil || n > 0 {
		return "", false, err
	}
	key = NewKey()
	err = s.CreateProject(ctx, domain.Project{ID: domain.NewID("prj"), Name: "default", KeyHash: HashKey(key), CreatedAt: now})
	return key, err == nil, err
}

// Service holds what the API and the dashboard both do, so the two cannot
// drift apart.
type Service struct {
	Store     store.Store
	Endpoints trap.Endpoints
	Client    *http.Client
	Now       func() time.Time
	Log       *slog.Logger
	// Drops reports touches the flood limit discarded. Nil reports none.
	Drops DropCounter
}

// DropCounter is the part of the collector that counts dropped touches.
type DropCounter interface {
	DroppedByTrap() map[string]int64
}

// ListTraps lists a project's traps with their totals, including the
// touches the flood limit dropped since the server started.
func (s *Service) ListTraps(ctx context.Context, projectID string) ([]domain.TrapSummary, error) {
	traps, err := s.Store.ListTraps(ctx, projectID)
	if err != nil || s.Drops == nil {
		return traps, err
	}
	dropped := s.Drops.DroppedByTrap()
	for i := range traps {
		traps[i].Dropped = dropped[traps[i].ID]
	}
	return traps, nil
}

// Dropped is how many touches of one trap the flood limit discarded since
// the server started.
func (s *Service) Dropped(trapID string) int64 {
	if s.Drops == nil {
		return 0
	}
	return s.Drops.DroppedByTrap()[trapID]
}

// RotateKey gives a project a new API key and returns it. The old key and
// every dashboard session signed in with it stop working at once.
func RotateKey(ctx context.Context, s store.Store, projectID string) (string, error) {
	key := NewKey()
	if err := s.SetProjectKeyHash(ctx, projectID, HashKey(key)); err != nil {
		return "", err
	}
	return key, nil
}

// TrapInput is the request to create a trap.
type TrapInput struct {
	Kind     domain.Kind       `json:"kind"`
	Name     string            `json:"name"`
	Note     string            `json:"note"`
	Location string            `json:"location"`
	Params   map[string]string `json:"params"`
}

// InputError is a mistake in what the caller sent.
type InputError struct{ msg string }

func (e InputError) Error() string { return e.msg }

func bad(format string, args ...any) error { return InputError{fmt.Sprintf(format, args...)} }

// CreateTrap validates, stores and renders a new trap.
func (s *Service) CreateTrap(ctx context.Context, projectID string, in TrapInput) (domain.Trap, trap.Artifact, error) {
	tok, err := token.New()
	if err != nil {
		return domain.Trap{}, trap.Artifact{}, err
	}
	for k, v := range in.Params {
		if len(k) > 64 || len(v) > 600 {
			return domain.Trap{}, trap.Artifact{}, bad("parameter %q is too long", k)
		}
	}
	if len(in.Name) > 120 || len(in.Note) > 2000 || len(in.Location) > 80 || len(in.Params) > 16 {
		return domain.Trap{}, trap.Artifact{}, bad("name, note or parameters are too long")
	}
	t := domain.Trap{ID: domain.NewID("trp"), ProjectID: projectID, Token: tok, Kind: in.Kind,
		Name: strings.TrimSpace(in.Name), Note: strings.TrimSpace(in.Note), Location: strings.TrimSpace(in.Location), Params: in.Params, CreatedAt: s.Now()}
	if err := trap.Validate(t, s.Endpoints); err != nil {
		return t, trap.Artifact{}, InputError{err.Error()}
	}
	art, err := trap.Render(t, s.Endpoints)
	if err != nil {
		return t, art, err
	}
	if err := s.Store.CreateTrap(ctx, t); err != nil {
		return t, art, err
	}
	return t, art, nil
}

// SinkInput is the request to add an alert sink.
type SinkInput struct {
	Kind   string `json:"kind"`
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

// CreateSink validates and stores a sink.
func (s *Service) CreateSink(ctx context.Context, projectID string, in SinkInput) (domain.Sink, error) {
	if in.Kind != domain.SinkWebhook && in.Kind != domain.SinkSlack {
		return domain.Sink{}, bad("sink kind must be %q or %q", domain.SinkWebhook, domain.SinkSlack)
	}
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(in.URL) > 2000 {
		return domain.Sink{}, bad("sink url must be an http or https address")
	}
	if len(in.Secret) > 256 {
		return domain.Sink{}, bad("sink secret is too long")
	}
	k := domain.Sink{ID: domain.NewID("snk"), ProjectID: projectID, Kind: in.Kind, URL: u.String(), Secret: in.Secret, CreatedAt: s.Now()}
	return k, s.Store.CreateSink(ctx, k)
}

// TestSink sends one sample alert straight to a sink and reports the outcome.
func (s *Service) TestSink(ctx context.Context, projectID, sinkID string) error {
	sink, err := s.Store.SinkByID(ctx, projectID, sinkID)
	if err != nil {
		return err
	}
	now := s.Now()
	t := domain.Trap{ID: "trp_test", Name: "test alert", Kind: domain.KindInstruction, Note: "Sent from antlion to check this sink."}
	b := domain.Bite{ID: "bit_test", TrapID: t.ID, ProjectID: projectID, At: now, Channel: domain.ChannelHTTP, SourceIP: "192.0.2.1", Client: "curl", UserAgent: "curl/8", Method: "GET", Path: "/t/test"}
	payload, err := alert.Build("alr_test", t, b, 0)
	if err != nil {
		return err
	}
	return alert.Send(ctx, s.Client, sink, payload, now)
}

// Handler returns the JSON API under /v1.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/traps", s.auth(s.listTraps))
	mux.HandleFunc("POST /v1/traps", s.auth(s.createTrap))
	mux.HandleFunc("GET /v1/traps/{id}", s.auth(s.getTrap))
	mux.HandleFunc("DELETE /v1/traps/{id}", s.auth(s.disableTrap))
	mux.HandleFunc("GET /v1/bites", s.auth(s.listBites))
	mux.HandleFunc("GET /v1/sinks", s.auth(s.listSinks))
	mux.HandleFunc("POST /v1/sinks", s.auth(s.createSink))
	mux.HandleFunc("DELETE /v1/sinks/{id}", s.auth(s.deleteSink))
	mux.HandleFunc("POST /v1/sinks/{id}/test", s.auth(s.testSink))
	return mux
}

type handler func(w http.ResponseWriter, r *http.Request, p domain.Project)

func (s *Service) auth(next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || key == "" {
			writeErr(w, http.StatusUnauthorized, "send the API key as: Authorization: Bearer <key>")
			return
		}
		p, err := s.Store.ProjectByKeyHash(r.Context(), HashKey(strings.TrimSpace(key)))
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusUnauthorized, "unknown API key")
			return
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		next(w, r, p)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Service) fail(w http.ResponseWriter, err error) {
	var in InputError
	switch {
	case errors.As(err, &in):
		writeErr(w, http.StatusBadRequest, in.Error())
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not found")
	default:
		s.Log.Error("api", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return bad("invalid JSON body: %v", err)
	}
	return nil
}

func (s *Service) listTraps(w http.ResponseWriter, r *http.Request, p domain.Project) {
	traps, err := s.ListTraps(r.Context(), p.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	if traps == nil {
		traps = []domain.TrapSummary{}
	}
	writeJSON(w, 200, map[string]any{"traps": traps})
}

func (s *Service) createTrap(w http.ResponseWriter, r *http.Request, p domain.Project) {
	var in TrapInput
	if err := decode(w, r, &in); err != nil {
		s.fail(w, err)
		return
	}
	t, art, err := s.CreateTrap(r.Context(), p.ID, in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"trap": t, "artifact": art})
}

func (s *Service) getTrap(w http.ResponseWriter, r *http.Request, p domain.Project) {
	t, err := s.Store.TrapByID(r.Context(), p.ID, r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	art, err := trap.Render(t, s.Endpoints)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"trap": t, "artifact": art, "dropped": s.Dropped(t.ID)})
}

func (s *Service) disableTrap(w http.ResponseWriter, r *http.Request, p domain.Project) {
	if err := s.Store.DisableTrap(r.Context(), p.ID, r.PathValue("id"), s.Now()); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) listBites(w http.ResponseWriter, r *http.Request, p domain.Project) {
	f := store.BiteFilter{TrapID: r.URL.Query().Get("trap")}
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			s.fail(w, bad("limit must be a positive number"))
			return
		}
		f.Limit = n
	}
	if v := r.URL.Query().Get("before"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			s.fail(w, bad("before must be an RFC 3339 time"))
			return
		}
		f.Before = t
	}
	bites, err := s.Store.ListBites(r.Context(), p.ID, f)
	if err != nil {
		s.fail(w, err)
		return
	}
	if bites == nil {
		bites = []domain.Bite{}
	}
	writeJSON(w, 200, map[string]any{"bites": bites})
}

func (s *Service) listSinks(w http.ResponseWriter, r *http.Request, p domain.Project) {
	sinks, err := s.Store.ListSinks(r.Context(), p.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	if sinks == nil {
		sinks = []domain.Sink{}
	}
	writeJSON(w, 200, map[string]any{"sinks": sinks})
}

func (s *Service) createSink(w http.ResponseWriter, r *http.Request, p domain.Project) {
	var in SinkInput
	if err := decode(w, r, &in); err != nil {
		s.fail(w, err)
		return
	}
	k, err := s.CreateSink(r.Context(), p.ID, in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"sink": k})
}

func (s *Service) deleteSink(w http.ResponseWriter, r *http.Request, p domain.Project) {
	if err := s.Store.DeleteSink(r.Context(), p.ID, r.PathValue("id")); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) testSink(w http.ResponseWriter, r *http.Request, p domain.Project) {
	err := s.TestSink(r.Context(), p.ID, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		s.fail(w, err)
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"delivered": false, "error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"delivered": true})
}
