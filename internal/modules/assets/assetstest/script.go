//go:build dbtest

package assetstest

import (
	"context"
	"sync"
)

// Script is the scripted round core shared by the provider fixture
// fetchers. Rounds are keyed by resource type and unit location (the region
// for regional units, the zone for zone units, "global" for global units)
// and consumed in order; the last round of a key repeats until a new round
// is queued, which then serves the next fetch. A key without rounds yields
// an empty, successful fetch.
type Script struct {
	mu       sync.Mutex
	rounds   map[scriptKey]*scriptQueue
	barriers map[string][]*barrier
}

type scriptKey struct{ resourceType, location string }

type scriptQueue struct {
	rounds     []scriptRound
	servedLast bool // the sole remaining round has been served at least once
}

type scriptRound struct {
	items any
	err   error
}

type barrier struct {
	reached chan struct{}
	release chan struct{}
	once    sync.Once
}

// Round queues items for a later Fetch of (resourceType, location).
func (s *Script) Round(resourceType, location string, items any) {
	s.push(resourceType, location, scriptRound{items: items})
}

// Fail queues a failing Fetch of (resourceType, location).
func (s *Script) Fail(resourceType, location string, err error) {
	s.push(resourceType, location, scriptRound{err: err})
}

func (s *Script) push(resourceType, location string, r scriptRound) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rounds == nil {
		s.rounds = map[scriptKey]*scriptQueue{}
	}
	k := scriptKey{resourceType, location}
	q := s.rounds[k]
	if q == nil {
		q = &scriptQueue{}
		s.rounds[k] = q
	}
	if q.servedLast {
		q.rounds, q.servedLast = nil, false
	}
	q.rounds = append(q.rounds, r)
}

// Barrier arms a one-shot barrier on the next Fetch of resourceType (any
// location). That Fetch reads its round, closes reached and then waits for
// release (or its context) before returning, so the caller observes the
// window between the fetch and the publish transaction. release is
// idempotent.
func (s *Script) Barrier(resourceType string) (reached <-chan struct{}, release func()) {
	b := &barrier{reached: make(chan struct{}), release: make(chan struct{})}
	s.mu.Lock()
	if s.barriers == nil {
		s.barriers = map[string][]*barrier{}
	}
	s.barriers[resourceType] = append(s.barriers[resourceType], b)
	s.mu.Unlock()
	return b.reached, func() { b.once.Do(func() { close(b.release) }) }
}

// Next takes the next round of (resourceType, location), then waits at an
// armed barrier of resourceType before returning it.
func (s *Script) Next(ctx context.Context, resourceType, location string) (any, error) {
	s.mu.Lock()
	var r scriptRound
	if q := s.rounds[scriptKey{resourceType, location}]; q != nil && len(q.rounds) > 0 {
		r = q.rounds[0]
		if len(q.rounds) > 1 {
			q.rounds = q.rounds[1:]
		} else {
			q.servedLast = true
		}
	}
	var b *barrier
	if armed := s.barriers[resourceType]; len(armed) > 0 {
		b, s.barriers[resourceType] = armed[0], armed[1:]
	}
	s.mu.Unlock()
	if b != nil {
		close(b.reached)
		select {
		case <-b.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return r.items, r.err
}
