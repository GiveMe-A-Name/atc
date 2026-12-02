package state

import (
	"testing"
	"time"
)

func TestEffectiveStateSweepReservoir(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)
	tDone := t0.Add(5 * time.Minute)

	s := Session{
		ID:          "s1",
		RawState:    StateReady,
		CompletedAt: &tDone,
	}

	// Ready surfaces truthfully in real time without being disguised as working.
	if got := s.EffectiveState(t0); got != StateReady {
		t.Fatalf("expected %q immediately on completion, got %q", StateReady, got)
	}

	// Once marked seen, it falls back to idle.
	s.SeenAfterComplete = true
	if got := s.EffectiveState(t0); got != StateIdle {
		t.Fatalf("expected %q when seen_after_complete=true, got %q", StateIdle, got)
	}

	// ask, perm, and err always surface immediately.
	for _, urgent := range []string{StateAsk, StatePerm, StateErr} {
		u := Session{ID: "u", RawState: urgent, CompletedAt: &tDone}
		if got := u.EffectiveState(t0); got != urgent {
			t.Fatalf("expected %q immediately, got %q", urgent, got)
		}
	}
}

func TestStoreAtomicIOAndStableOrder(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	base := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)
	s2 := Session{ID: "b", Sector: "alpha", Agent: "codex", Title: "second", RawState: StateRun, CreatedAt: base.Add(time.Minute), UpdatedAt: base.Add(time.Minute)}
	s1 := Session{ID: "a", Sector: "alpha", Agent: "claude", Title: "first", RawState: StateRun, CreatedAt: base, UpdatedAt: base.Add(10 * time.Minute)}

	if err := store.Save(s2); err != nil {
		t.Fatalf("Save s2: %v", err)
	}
	if err := store.Save(s1); err != nil {
		t.Fatalf("Save s1: %v", err)
	}

	// Even though s1 has newer UpdatedAt, CreatedAt order must remain strictly s1 -> s2.
	all, err := store.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(all) != 2 || all[0].ID != "a" || all[1].ID != "b" {
		t.Fatalf("unexpected order: %+v", all)
	}

	if err := store.Delete("a"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	all, _ = store.LoadAll()
	if len(all) != 1 || all[0].ID != "b" {
		t.Fatalf("unexpected after delete: %+v", all)
	}
}
