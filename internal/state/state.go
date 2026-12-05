package state

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"time"

	"github.com/qixuan/atc/internal/atomicfile"
)

const (
	StateIdle    = "idle"    // dim warm gray: idle / newly created / read
	StateWorking = "working" // soft blue + spinner: actively running a turn
	StateReady   = "ready"   // sage green: unread completion
	StateAsk     = "ask"     // amber: needs human decision/answer
	StatePerm    = "perm"    // warm violet: needs quick permission approval
	StateErr     = "err"     // coral red: actual failure (network/API/upstream/crash)
)

type Session struct {
	ID               string    `json:"id"`
	Sector           string    `json:"sector"`
	Agent            string    `json:"agent"`
	AgentSessionID   string    `json:"agent_session_id,omitempty"`
	CodexTurnID      string    `json:"codex_turn_id,omitempty"`
	CodexInterrupted bool      `json:"codex_interrupted,omitempty"`
	CodexCompacting  bool      `json:"codex_compacting,omitempty"`
	Title            string    `json:"title"`
	TitleLocked      bool      `json:"title_locked,omitempty"`
	Cwd              string    `json:"cwd"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
	status           Status
}

// Status is a snapshot; only Session's transition methods change stored status.
type Status struct {
	RawState          string     `json:"raw_state"`
	Reason            string     `json:"reason,omitempty"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
	SeenAfterComplete bool       `json:"seen_after_complete,omitempty"`
	LastReply         string     `json:"last_reply,omitempty"`
}

func (s Session) Status() Status {
	status := s.status
	if status.CompletedAt != nil {
		at := *status.CompletedAt
		status.CompletedAt = &at
	}
	return status
}

// Keep the flat session JSON shared by existing records, hooks and live boards.
// sessionFields has Session's fields but not its JSON methods.
type sessionFields Session
type sessionJSON struct {
	*sessionFields
	*Status
}

func (s Session) MarshalJSON() ([]byte, error) {
	return json.Marshal(sessionJSON{(*sessionFields)(&s), &s.status})
}

func (s *Session) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, &sessionJSON{(*sessionFields)(s), &s.status})
}

// IsCleanIdle reports whether the session is already in a clean idle state
// with no stale status metadata left to clear.
func (s Session) IsCleanIdle() bool {
	return s.status == (Status{RawState: StateIdle})
}

// State transition methods are the single owner of Session status fields so callers
// cannot leave stale Reason, CompletedAt, SeenAfterComplete, or LastReply values behind.

func (s *Session) SetIdle() {
	s.status = Status{RawState: StateIdle}
}

func (s *Session) SetWorking() {
	s.status = Status{RawState: StateWorking}
}

func (s *Session) SetReady(at time.Time) {
	s.status = Status{RawState: StateReady, CompletedAt: &at}
}

func (s *Session) SetLastReply(reply string) {
	if s.status.RawState == StateReady {
		s.status.LastReply = strings.TrimSpace(reply)
	}
}

func (s *Session) SetAsk(reason string) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "confirm"
	}
	s.status = Status{RawState: StateAsk, Reason: reason}
}

func (s *Session) SetPerm(reason string) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "permission"
	}
	s.status = Status{RawState: StatePerm, Reason: reason}
}

func (s *Session) SetErr(reason string) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "error"
	}
	s.status = Status{RawState: StateErr, Reason: reason}
}

func (s *Session) MarkSeen() {
	if s.status.RawState == StateReady {
		s.status.SeenAfterComplete = true
	}
}

func (s *Session) ResumeIfCompleted() {
	if s.status.RawState == StateReady {
		s.SetWorking()
	}
}

// EffectiveState displays an acknowledged completion as idle without losing its reply.
func (s Session) EffectiveState() string {
	switch s.status.RawState {
	case StateWorking, StateErr, StatePerm, StateAsk:
		return s.status.RawState
	case StateReady:
		if !s.status.SeenAfterComplete {
			return StateReady
		}
	}
	return StateIdle
}

func NewID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano()&0xffffffff)
	}
	return hex.EncodeToString(b[:])
}

type Store struct {
	Dir string
}

func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Store{Dir: dir}, nil
}

func (st *Store) Path(id string) string {
	return filepath.Join(st.Dir, id+".json")
}

func (st *Store) lockWrites() (*os.File, error) { return atomicfile.LockDir(st.Dir) }

func (st *Store) Save(s Session) error {
	if err := os.MkdirAll(st.Dir, 0o755); err != nil {
		return err
	}
	lock, err := st.lockWrites()
	if err != nil {
		return err
	}
	defer lock.Close()
	return st.save(s)
}

func (st *Store) save(s Session) error {
	if s.UpdatedAt.IsZero() {
		s.UpdatedAt = time.Now()
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return st.commitChange(data, func() error {
		return atomicfile.Write(st.Path(s.ID), data, 0o600)
	})
}

func (st *Store) Load(id string) (Session, error) {
	var s Session
	data, err := os.ReadFile(st.Path(id))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	return s, nil
}

func (st *Store) Delete(id string) error {
	lock, err := st.lockWrites()
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	// A JSON string names a removed session. An object carries an updated session.
	data, err := json.Marshal(id)
	if err != nil {
		return err
	}
	err = st.commitChange(data, func() error { return os.Remove(st.Path(id)) })
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (st *Store) Update(id string, mutate func(*Session)) (Session, error) {
	return st.UpdateIf(id, func(s *Session) bool {
		mutate(s)
		return true
	})
}

// UpdateIf skips the write and board notification when mutate declines the event.
func (st *Store) UpdateIf(id string, mutate func(*Session) bool) (Session, error) {
	lock, err := st.lockWrites()
	if err != nil {
		return Session{}, err
	}
	defer lock.Close()
	s, err := st.Load(id)
	if err != nil {
		return s, err
	}
	if !mutate(&s) {
		return s, nil
	}
	s.UpdatedAt = time.Now()
	if err := st.save(s); err != nil {
		return s, err
	}
	return s, nil
}

// LoadAll returns all sessions sorted strictly by CreatedAt ascending
// so task positions never jump around when state updates occur.
func (st *Store) LoadAll() ([]Session, error) {
	entries, err := os.ReadDir(st.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Session
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(st.Dir, e.Name()))
		if err != nil {
			continue
		}
		var s Session
		if err := json.Unmarshal(data, &s); err != nil {
			continue
		}
		if s.ID == "" {
			s.ID = strings.TrimSuffix(e.Name(), ".json")
		}
		out = append(out, s)
	}
	sortSessions(out)
	return out, nil
}

func sortSessions(out []Session) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
}
