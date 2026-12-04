// Live boards share the last 16 committed session changes. Each board tracks its
// own cursor. The FIFO carries only a wakeup, so a full pipe already contains a
// sufficient notification. The JSON files remain authoritative across restarts.
package state

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	liveDir            = ".live-v1"
	recoveryFile       = ".live-recovery-v1"
	recoveryBytes      = 16 // missed-commit counter followed by journal generation
	historySize        = 16
	slotBytes          = 4096
	journalBytes       = 8 + historySize*slotBytes
	wakeChange    byte = 1
	wakeSnapshot  byte = 2
)

// ErrSnapshotBusy means concurrent commits overtook two consecutive scans.
// The subscription stays active and retries on its next update.
var ErrSnapshotBusy = errors.New("sessions changed during snapshot")

type journal []byte

type cursor struct {
	version  uint64
	recovery uint64
}

// The first eight bytes are page-aligned and visible across processes. Only
// this counter is accessed without the store flock. A reader that sees a new
// counter takes the lock before inspecting the corresponding slots.
func counter(mapping []byte) *uint64 { return (*uint64)(unsafe.Pointer(&mapping[0])) }

func (j journal) slot(version uint64) []byte {
	start := 8 + int((version-1)%historySize)*slotBytes
	return j[start : start+slotBytes]
}

// Called under lockWrites. Only the first subscriber creates the mapping.
func mapShared(path string, size int, create bool) ([]byte, error) {
	flags := os.O_RDWR
	if create {
		flags |= os.O_CREATE
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() != int64(size) {
		if !create {
			return nil, fmt.Errorf("unexpected size of %s: %d", path, info.Size())
		}
		if err := f.Truncate(int64(size)); err != nil {
			return nil, err
		}
	}
	return unix.Mmap(int(f.Fd()), 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
}

// The recovery generation lives with the durable records, independently of
// the notification directory. Advance it under the writer lock before any
// unjournaled commit, so even a lost final wake is visible to every board.
func (st *Store) markRecovery() error {
	f, err := os.OpenFile(filepath.Join(st.Dir, recoveryFile), os.O_RDWR, 0)
	if os.IsNotExist(err) { // no board has opened this store yet
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	var word [8]byte
	if _, err = f.ReadAt(word[:], 0); err != nil {
		return err
	}
	binary.NativeEndian.PutUint64(word[:], binary.NativeEndian.Uint64(word[:])+1)
	_, err = f.WriteAt(word[:], 0)
	return err
}

// commitChange runs inside the existing writer lock. Reserve the slot before
// changing durable state. If the hook dies between rename and publication, the
// empty slot directs every reader to recover the committed state from disk.
func (st *Store) commitChange(data []byte, persist func() error) error {
	dir := filepath.Join(st.Dir, liveDir)
	j, err := mapShared(filepath.Join(dir, "events"), journalBytes, false)
	if err != nil {
		markerErr := st.markRecovery()
		writeErr := persist()
		if !os.IsNotExist(err) {
			wakeBoards(dir, wakeSnapshot)
		}
		if markerErr != nil {
			return errors.Join(writeErr, markerErr)
		}
		return writeErr
	}
	defer unix.Munmap(j)
	version := atomic.LoadUint64(counter(j)) + 1
	slot := journal(j).slot(version)
	binary.LittleEndian.PutUint32(slot, 0)
	atomic.StoreUint64(counter(j), version)
	err = persist()
	if err == nil && len(data) <= len(slot)-4 {
		copy(slot[4:], data)
		binary.LittleEndian.PutUint32(slot, uint32(len(data)))
	}
	wakeBoards(dir, wakeChange)
	return err
}

func wakeBoards(dir string, reason byte) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return // each board also observes the in-memory counter
	}
	orphaned := false
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "board-") || e.Type()&os.ModeNamedPipe == 0 {
			continue
		}
		path := filepath.Join(dir, e.Name())
		fd, err := unix.Open(path, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if errors.Is(err, unix.ENXIO) {
			_ = os.Remove(path) // abandoned by an exited board
			orphaned = true
		}
		if err == nil {
			// EAGAIN means a wake is already pending. The shared counter also
			// covers any other wake failure without polling session files.
			_, _ = unix.Write(fd, []byte{reason})
			_ = unix.Close(fd)
		}
	}
	if orphaned {
		removeUnusedJournal(dir)
	}
}

// Subscription is one board's in-memory view of a Store.
type Subscription struct {
	store      *Store
	journal    journal
	pipe       *os.File
	wake       chan struct{}
	resync     atomic.Bool
	mu         sync.Mutex
	cursor     cursor
	recovery   []byte
	generation uint64
	sessions   map[string]Session
}

func (st *Store) Subscribe() (*Subscription, error) {
	lock, err := st.lockWrites()
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	dir := filepath.Join(st.Dir, liveDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "board-"+rand.Text())
	if err := unix.Mkfifo(path, 0o600); err != nil {
		return nil, err
	}
	// OpenFile disables runtime polling of Darwin FIFOs because kqueue may
	// miss last-writer EOF. We keep a writer open ourselves, and use NewFile
	// to register this nonblocking descriptor so Read waits for real wakeups.
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		os.Remove(path)
		return nil, err
	}
	pipe := os.NewFile(uintptr(fd), path)
	recovery, err := mapShared(filepath.Join(st.Dir, recoveryFile), recoveryBytes, true)
	if err != nil {
		pipe.Close()
		os.Remove(path)
		return nil, err
	}
	// Invalidate old mappings before publishing a replacement. This counter
	// outlives the FIFO directory, including when a whole directory is lost.
	events := filepath.Join(dir, "events")
	generation := counter(recovery[8:])
	info, err := os.Stat(events)
	if os.IsNotExist(err) || (err == nil && info.Size() != journalBytes) {
		atomic.AddUint64(generation, 1)
	}
	j, err := mapShared(events, journalBytes, true)
	if err != nil {
		unix.Munmap(recovery)
		pipe.Close()
		os.Remove(path)
		return nil, err
	}
	s := &Subscription{
		store: st, journal: j, recovery: recovery, generation: atomic.LoadUint64(generation),
		pipe: pipe, wake: make(chan struct{}, 1),
	}
	go s.readWakeups()
	return s, nil
}

func (s *Subscription) readWakeups() {
	defer close(s.wake)
	var b [256]byte
	for {
		n, err := s.pipe.Read(b[:])
		if err != nil {
			return
		}
		if bytes.IndexByte(b[:n], wakeSnapshot) >= 0 {
			s.resync.Store(true)
		}
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

func (s *Subscription) Wake() <-chan struct{} { return s.wake }

func (s *Subscription) head() (cursor, error) {
	if s.generation != atomic.LoadUint64(counter(s.recovery[8:])) {
		return cursor{}, errors.New("session journal replaced")
	}
	return cursor{version: atomic.LoadUint64(counter(s.journal)), recovery: atomic.LoadUint64(counter(s.recovery))}, nil
}

// Capture a commit boundary and at most 16 immutable payloads. The global
// lock is released before scanning files, decoding JSON, or sorting cards.
// A nil batch means the caller needs a durable snapshot.
func (s *Subscription) capture(after *cursor) (cursor, [][]byte, error) {
	lock, err := s.store.lockWrites()
	if err != nil {
		return cursor{}, nil, err
	}
	defer lock.Close()
	head, err := s.head()
	if err != nil {
		return cursor{}, nil, err
	}
	if after == nil || after.recovery != head.recovery || head.version-after.version > historySize {
		return head, nil, nil
	}
	batch := make([][]byte, 0, head.version-after.version)
	for v := after.version; v != head.version; v++ {
		slot := s.journal.slot(v + 1)
		n := binary.LittleEndian.Uint32(slot)
		if n == 0 || n > slotBytes-4 {
			return head, nil, nil
		}
		batch = append(batch, bytes.Clone(slot[4:4+n]))
	}
	return head, batch, nil
}

func (s *Subscription) Snapshot() ([]Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.journal == nil {
		return nil, os.ErrClosed
	}
	base, _, err := s.capture(nil)
	if err != nil {
		return nil, err
	}
	return s.snapshotFrom(base)
}

func (s *Subscription) snapshotFrom(base cursor) ([]Session, error) {
	// A long scan can itself overflow the ring. Restart from the new head
	// once, then yield to the UI and keep the last verified view.
	for range 2 {
		all, err := s.store.LoadAll()
		if err != nil {
			return nil, err
		}
		head, batch, err := s.capture(&base)
		if err != nil {
			return nil, err
		}
		base = head
		if batch == nil {
			continue
		}
		rows := make(map[string]Session, len(all))
		for _, row := range all {
			rows[row.ID] = row
		}
		if !applyChanges(rows, batch) {
			continue
		}
		s.sessions = rows
		s.cursor = head
		if len(batch) == 0 {
			return all, nil
		}
		return s.sorted(), nil
	}
	s.resync.Store(true)
	return nil, ErrSnapshotBusy
}

// Changes checks shared memory without I/O on an unchanged board.
func (s *Subscription) Changes() ([]Session, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.journal == nil {
		return nil, false, os.ErrClosed
	}
	force := s.resync.Swap(false)
	head, err := s.head()
	if err != nil {
		return nil, false, err
	}
	if !force && s.sessions != nil && head == s.cursor {
		return nil, false, nil
	}
	head, batch, err := s.capture(&s.cursor)
	if err != nil {
		return nil, false, err
	}
	if force || s.sessions == nil || batch == nil || !applyChanges(s.sessions, batch) {
		all, err := s.snapshotFrom(head)
		return all, err == nil, err
	}
	s.cursor = head
	return s.sorted(), true, nil
}

func (s *Subscription) sorted() []Session {
	all := make([]Session, 0, len(s.sessions))
	for _, row := range s.sessions {
		all = append(all, row)
	}
	sortSessions(all)
	return all
}

func applyChanges(rows map[string]Session, batch [][]byte) bool {
	for _, data := range batch {
		if data[0] == '"' {
			var id string
			if json.Unmarshal(data, &id) != nil {
				return false
			}
			delete(rows, id)
		} else {
			var row Session
			if json.Unmarshal(data, &row) != nil || row.ID == "" {
				return false
			}
			rows[row.ID] = row
		}
	}
	return true
}

func (s *Subscription) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.journal == nil {
		return
	}
	lock, err := s.store.lockWrites()
	s.pipe.Close()
	unix.Munmap(s.journal)
	unix.Munmap(s.recovery)
	s.journal = nil
	if err != nil {
		return
	}
	defer lock.Close()
	path := s.pipe.Name()
	os.Remove(path)
	removeUnusedJournal(filepath.Dir(path))
}

// Called under lockWrites so a new board cannot be midway through registration.
func removeUnusedJournal(dir string) {
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) == 1 && entries[0].Name() == "events" {
		os.Remove(filepath.Join(dir, "events"))
		os.Remove(dir)
	}
}
