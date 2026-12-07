package dsmfake

import (
	"slices"
	"sync"
	"time"
)

// Serial writes: a test can have a family check that the provider never lets
// two of its writes overlap, where DSM may lose one of them. Each write is
// then held for a while before it is served, so that calls the provider does
// not serialise meet, and a call that arrives while a write is held fails the
// test. The hold is outside f.mu, so the calls really do meet.

// serialHold is how long a write is held while a family checks its writes.
const serialHold = 150 * time.Millisecond

type serialWrites struct {
	mu sync.Mutex
	// reads is whether a read that arrives while a write is held fails the
	// test too: the provider holds its lock from the read before a write to
	// the read after it.
	reads bool
	// confirms, when set, names the reads that confirm a write: a write
	// that arrives before the read that confirms the previous one fails the
	// test.
	confirms func(key string) bool
	held     []string
	pending  string
}

// checkSerialWrites turns the check on for the writes of group.
func (f *Fake) checkSerialWrites(group string, s *serialWrites) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.state["serial "+group] = s
}

// serialWritesOf returns the check a test turned on for group, or nil.
func (f *Fake) serialWritesOf(group string) *serialWrites {
	f.mu.Lock()
	defer f.mu.Unlock()

	s, _ := f.state["serial "+group].(*serialWrites)

	return s
}

// enterSerial is called before key of group is served, outside f.mu. It
// fails the test when key arrives while a write of group is held, holds key
// when it is a write, and returns the function to call once key is served.
func (f *Fake) enterSerial(group, key string, write bool) (done func()) {
	s := f.serialWritesOf(group)
	if s == nil {
		return func() {}
	}

	s.mu.Lock()

	if len(s.held) > 0 && (write || s.reads) {
		f.t.Errorf("dsmfake: %s arrived while %s was being served; the provider must not let these calls overlap", key, s.held[0])
	}

	if write && s.pending != "" {
		f.t.Errorf("dsmfake: %s arrived before the read that confirms %s; the provider must hold its lock until then", key, s.pending)
	}

	if !write {
		if s.confirms != nil && s.confirms(key) {
			s.pending = ""
		}

		s.mu.Unlock()

		return func() {}
	}

	s.held = append(s.held, key)
	s.mu.Unlock()

	time.Sleep(serialHold)

	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()

		if i := slices.Index(s.held, key); i >= 0 {
			s.held = slices.Delete(s.held, i, i+1)
		}

		if s.confirms != nil {
			s.pending = key
		}
	}
}
