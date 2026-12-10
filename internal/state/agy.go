package state

import (
	"os"
	"time"
)

// ReconcileAgyActivity accepts snapshots only for an already-working root
// conversation. Status-line snapshots do not carry turn IDs or timestamps;
// observed is when this callback started, before it read the snapshot.
func (st *Store) ReconcileAgyActivity(id, conversation string, active bool, observed time.Time) error {
	lock, err := st.lockWrites()
	if err != nil {
		return err
	}
	defer lock.Close()
	s, err := st.Load(id)
	if err != nil || s.Agent != "agy" || s.AgentSessionID != conversation || s.RawState != StateWorking || s.UpdatedAt.After(observed) {
		return err
	}
	if !active && !s.AgyActivitySeen {
		return nil // startup idle (or the previous turn's late idle)
	}
	// A duplicate busy report need not rewrite the card, change its visible
	// UpdatedAt, or wake boards. Use the file's mtime as the ordering fence
	// for that report; normal card writes already replace the file under the
	// same lock. Never move the fence backwards for a slower callback.
	path := st.Path(id)
	info, err := os.Stat(path)
	if err != nil || info.ModTime().After(observed) {
		return err
	}
	if active && s.AgyActivitySeen {
		return os.Chtimes(path, observed, observed)
	}
	s.AgyActivitySeen = active
	if !active {
		s.SetIdle()
	}
	s.UpdatedAt = time.Now()
	return st.save(s)
}
