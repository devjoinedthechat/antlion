package api

import (
	"context"
	"testing"
)

type fixedDrops map[string]int64

func (f fixedDrops) DroppedByTrap() map[string]int64 { return f }

func TestTrapsShowTouchesDroppedByTheFloodLimit(t *testing.T) {
	e := newEnv(t)
	code, created := e.call(e.key, "POST", "/v1/traps", map[string]any{"kind": "instruction", "name": "n"})
	if code != 201 {
		t.Fatalf("create: %d", code)
	}
	id := created["trap"].(map[string]any)["id"].(string)
	e.svc.Drops = fixedDrops{id: 42}

	_, list := e.call(e.key, "GET", "/v1/traps", nil)
	if got := list["traps"].([]any)[0].(map[string]any)["dropped"]; got != float64(42) {
		t.Fatalf("listed dropped = %v, want 42", got)
	}
	_, one := e.call(e.key, "GET", "/v1/traps/"+id, nil)
	if one["dropped"] != float64(42) {
		t.Fatalf("trap dropped = %v, want 42", one["dropped"])
	}
}

func TestRotateKeyRetiresTheOldOne(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p, err := e.svc.Store.ProjectByKeyHash(ctx, HashKey(e.key))
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := RotateKey(ctx, e.svc.Store, p.ID)
	if err != nil || fresh == e.key {
		t.Fatalf("rotate: %q %v", fresh, err)
	}
	if code, _ := e.call(e.key, "GET", "/v1/traps", nil); code != 401 {
		t.Fatalf("the old key still works: %d", code)
	}
	if code, _ := e.call(fresh, "GET", "/v1/traps", nil); code != 200 {
		t.Fatalf("the new key does not work: %d", code)
	}
	if code, _ := e.call(e.key2, "GET", "/v1/traps", nil); code != 200 {
		t.Fatalf("another project's key stopped working: %d", code)
	}
}
