package state

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	StateIdle       = "idle"        // dim warm gray: idle / newly created / read
	StateWorking    = "working"     // soft blue + spinner: actively running a turn
	StateReadyQuiet = "ready_quiet" // quiet dim green hairline: finished during active sweep countdown
	StateReady      = "ready"       // lifted sage green: sweep-due unread completion
	StateAsk        = "ask"         // amber: needs human decision/answer
	StatePerm       = "perm"        // warm violet: needs quick permission approval
	StateErr        = "err"         // coral red: actual failure (network/API/upstream/crash)
)

type Session struct {
	ID                string     `json:"id"`
	Sector            string     `json:"sector"`
	Agent             string     `json:"agent"`
	AgentSessionID    string     `json:"agent_session_id,omitempty"`
	Title             string     `json:"title"`
	TitleLocked       bool       `json:"title_locked,omitempty"`
	RawState          string     `json:"raw_state"`
	Reason            string     `json:"reason,omitempty"`
	Cwd               string     `json:"cwd"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
	SeenAfterComplete bool       `json:"seen_after_complete,omitempty"`
	LastReply         string     `json:"last_reply,omitempty"`
}

// IsCleanIdle reports whether the session is already in a clean idle state
// with no stale status metadata left to clear.
func (s Session) IsCleanIdle() bool {
	return s.RawState == StateIdle && s.Reason == "" && s.CompletedAt == nil && !s.SeenAfterComplete && s.LastReply == ""
}

// State transition methods are the single owner of Session status fields so callers
// cannot leave stale Reason, CompletedAt, SeenAfterComplete, or LastReply values behind.

func (s *Session) SetIdle() {
	s.RawState = StateIdle
	s.Reason = ""
	s.CompletedAt = nil
	s.SeenAfterComplete = false
	s.LastReply = ""
}

func (s *Session) SetWorking() {
	s.RawState = StateWorking
	s.Reason = ""
	s.CompletedAt = nil
	s.SeenAfterComplete = false
	s.LastReply = ""
}

func (s *Session) SetReady(at time.Time) {
	s.RawState = StateReady
	s.Reason = ""
	t := at
	s.CompletedAt = &t
	s.SeenAfterComplete = false
	s.LastReply = ""
}

func (s *Session) SetLastReply(reply string) {
	if s.RawState == StateReady {
		s.LastReply = strings.TrimSpace(reply)
	}
}

func (s *Session) SetAsk(reason string) {
	s.RawState = StateAsk
	s.Reason = strings.TrimSpace(reason)
	if s.Reason == "" {
		s.Reason = "confirm"
	}
	s.CompletedAt = nil
	s.SeenAfterComplete = false
	s.LastReply = ""
}

func (s *Session) SetPerm(reason string) {
	s.RawState = StatePerm
	s.Reason = strings.TrimSpace(reason)
	if s.Reason == "" {
		s.Reason = "permission"
	}
	s.CompletedAt = nil
	s.SeenAfterComplete = false
	s.LastReply = ""
}

func (s *Session) SetErr(reason string) {
	s.RawState = StateErr
	s.Reason = strings.TrimSpace(reason)
	if s.Reason == "" {
		s.Reason = "error"
	}
	s.CompletedAt = nil
	s.SeenAfterComplete = false
	s.LastReply = ""
}

func (s *Session) MarkSeen() {
	if s.RawState == StateReady {
		s.SeenAfterComplete = true
	}
}

func (s *Session) ResumeIfCompleted() {
	if s.RawState == StateReady {
		s.SetWorking()
	}
}

// EffectiveState applies two-stage readiness with the automatic sweep cadence:
//   - err (coral red), perm (warm violet), and ask (amber) surface immediately.
//   - ready finished during the active sweep countdown displays as ready_quiet
//     (honestly stopped with a dim green hairline, no spinner, no background lift).
//   - once sweep opens (lastSweepAt >= completed_at), ready lifts into highlighted sage green.
//   - working stays soft steel-blue; idle stays dim warm gray.
func (s Session) EffectiveState(lastSweepAt time.Time) string {
	switch s.RawState {
	case StateErr, StatePerm, StateAsk:
		return s.RawState
	case StateReady:
		if s.SeenAfterComplete {
			return StateIdle
		}
		if s.CompletedAt != nil && s.CompletedAt.After(lastSweepAt) {
			return StateReadyQuiet
		}
		return StateReady
	case StateWorking:
		return StateWorking
	default:
		return StateIdle
	}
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

// Hook processes and the board can update the same session concurrently. Lock
// the directory because each save replaces the session file with a new inode.
func (st *Store) lockWrites() (*os.File, error) {
	dir, err := os.Open(st.Dir)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil // closing the descriptor releases the lock
}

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
	final := st.Path(s.ID)
	tmp := fmt.Sprintf("%s.%d.tmp", final, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, final)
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
	err = os.Remove(st.Path(id))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (st *Store) Update(id string, mutate func(*Session)) (Session, error) {
	lock, err := st.lockWrites()
	if err != nil {
		return Session{}, err
	}
	defer lock.Close()
	s, err := st.Load(id)
	if err != nil {
		return s, err
	}
	mutate(&s)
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
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (st *Store) Watch(ctx context.Context) (<-chan struct{}, error) {
	if err := os.MkdirAll(st.Dir, 0o755); err != nil {
		return nil, err
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if err := w.Add(st.Dir); err != nil {
		w.Close()
		return nil, err
	}
	ch := make(chan struct{}, 1)
	go func() {
		defer w.Close()
		defer close(ch)
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-w.Events:
				if !ok {
					return
				}
				if !strings.HasSuffix(ev.Name, ".json") {
					continue
				}
				select {
				case ch <- struct{}{}:
				default:
				}
			case _, ok := <-w.Errors:
				if !ok {
					return
				}
			}
		}
	}()
	return ch, nil
}
