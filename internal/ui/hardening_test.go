package ui

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/devjoinedthechat/antlion/internal/api"
)

type fixedDrops map[string]int64

func (f fixedDrops) DroppedByTrap() map[string]int64 { return f }

func TestDashboardShowsTouchesDroppedByTheFloodLimit(t *testing.T) {
	s := newSite(t)
	s.login()
	_, body := s.post("/traps", map[string][]string{"kind": {"instruction"}, "name": {"n"}})
	id := regexp.MustCompile(`/traps/(trp_[0-9a-f]+)/disable`).FindStringSubmatch(body)[1]
	if _, body := s.get("/"); strings.Contains(body, "flood limit") {
		t.Fatal("the overview mentions drops when there were none")
	}
	s.svc.Drops = fixedDrops{id: 1234}
	if _, body := s.get("/"); !strings.Contains(body, "1234 touches were over the flood limit") {
		t.Errorf("the overview does not show the drops:\n%s", body)
	}
	if _, body := s.get("/traps/" + id); !strings.Contains(body, ">1234</span> over the flood limit since the server started") {
		t.Errorf("the trap page does not show the drops:\n%s", body)
	}
}

func TestRotatingTheKeyEndsDashboardSessions(t *testing.T) {
	s := newSite(t)
	s.login()
	if code, body := s.get("/traps"); code != 200 || strings.Contains(body, `name="key"`) {
		t.Fatal("not signed in")
	}
	ctx := context.Background()
	fresh, err := api.RotateKey(ctx, s.svc.Store, mustProject(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if _, body := s.get("/traps"); !strings.Contains(body, `name="key"`) {
		t.Fatal("a session signed in with the old key still works after the key was replaced")
	}
	s.key = fresh
	s.login()
}
