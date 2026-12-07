package capture

import (
	"sync"
	"time"
)

// Store is a bounded, concurrency-safe log of entries. Every mutation bumps a
// global sequence number so the UI can poll for "everything changed since N".
type Store struct {
	mu         sync.RWMutex
	entries    []*Entry // ascending by ID
	byID       map[uint64]*Entry
	nextID     uint64
	seq        uint64
	epoch      uint64 // bumped by Clear so pollers know to reset
	bytes      int64
	maxEntries int
	maxBytes   int64
	paused     bool
}

// Limits bounds store memory.
type Limits struct {
	MaxEntries int   // oldest entries are evicted beyond this
	MaxBytes   int64 // approximate total captured body bytes
}

// DefaultLimits are used when a zero value is passed to NewStore.
var DefaultLimits = Limits{MaxEntries: 10000, MaxBytes: 1 << 30}

// NewStore creates an empty store.
func NewStore(l Limits) *Store {
	if l.MaxEntries <= 0 {
		l.MaxEntries = DefaultLimits.MaxEntries
	}
	if l.MaxBytes <= 0 {
		l.MaxBytes = DefaultLimits.MaxBytes
	}
	return &Store{byID: map[uint64]*Entry{}, maxEntries: l.MaxEntries, maxBytes: l.MaxBytes, epoch: 1}
}

// Add records a new entry and returns its ID, or 0 if recording is paused.
// The passed entry is owned by the store afterwards.
func (s *Store) Add(e *Entry) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused {
		return 0
	}
	s.nextID++
	s.seq++
	e.ID = s.nextID
	e.Seq = s.seq
	if e.State == "" {
		e.State = StatePending
	}
	if e.StartedAt.IsZero() {
		e.StartedAt = time.Now()
	}
	s.entries = append(s.entries, e)
	s.byID[e.ID] = e
	s.bytes += e.memSize()
	s.evictLocked()
	return e.ID
}

// Update applies fn to the entry with the given ID under the store lock.
// It is a no-op for id 0 (paused) or evicted entries.
func (s *Store) Update(id uint64, fn func(e *Entry)) {
	if id == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.byID[id]
	if !ok {
		return
	}
	before := e.memSize()
	fn(e)
	s.seq++
	e.Seq = s.seq
	s.bytes += e.memSize() - before
	s.evictLocked()
}

func (s *Store) evictLocked() {
	n := 0
	for len(s.entries)-n > s.maxEntries || (s.bytes > s.maxBytes && len(s.entries)-n > 1) {
		old := s.entries[n]
		s.bytes -= old.memSize()
		delete(s.byID, old.ID)
		s.entries[n] = nil
		n++
	}
	if n > 0 {
		s.entries = append(s.entries[:0:0], s.entries[n:]...)
	}
}

// Get returns a copy of an entry.
func (s *Store) Get(id uint64) (*Entry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.byID[id]
	if !ok {
		return nil, false
	}
	return e.clone(), true
}

// Snapshot returns copies of the given entries (or all entries if ids is empty).
func (s *Store) Snapshot(ids []uint64) []*Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*Entry
	if len(ids) == 0 {
		out = make([]*Entry, 0, len(s.entries))
		for _, e := range s.entries {
			out = append(out, e.clone())
		}
		return out
	}
	for _, id := range ids {
		if e, ok := s.byID[id]; ok {
			out = append(out, e.clone())
		}
	}
	return out
}

// Changes is the response to a poll.
type Changes struct {
	Epoch   uint64    `json:"epoch"`
	Seq     uint64    `json:"seq"`
	MinID   uint64    `json:"minId"` // entries below this were evicted
	Count   int       `json:"count"`
	Paused  bool      `json:"paused"`
	Entries []Summary `json:"entries"`
}

// Since returns summaries of entries changed after seq. If epoch differs from
// the current epoch, everything is returned.
func (s *Store) Since(epoch, seq uint64) Changes {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if epoch != s.epoch {
		seq = 0
	}
	c := Changes{Epoch: s.epoch, Seq: s.seq, Count: len(s.entries), Paused: s.paused, Entries: []Summary{}}
	if len(s.entries) > 0 {
		c.MinID = s.entries[0].ID
	}
	if seq >= s.seq {
		return c
	}
	for _, e := range s.entries {
		if e.Seq > seq {
			c.Entries = append(c.Entries, e.Summarize())
		}
	}
	return c
}

// Clear drops every entry.
func (s *Store) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = nil
	s.byID = map[uint64]*Entry{}
	s.bytes = 0
	s.epoch++
	s.seq++
}

// SetPaused stops (or resumes) recording new entries. Traffic keeps flowing.
func (s *Store) SetPaused(p bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused != p {
		s.paused = p
		s.seq++
	}
}

// Paused reports whether recording is paused.
func (s *Store) Paused() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.paused
}

// Len returns the number of stored entries.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.entries)
}
