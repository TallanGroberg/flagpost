// Package store records experiment exposures and conversions and reports
// the unique-user counts that results are computed from.
//
// Counting rules, by design:
//
//   - An exposure counts once per user per experiment. Repeat exposures,
//     from retries or multiple devices, are duplicates. Counting them
//     would inflate the denominator with correlated observations and make
//     p-values artificially small.
//   - A conversion counts only for a user already exposed to that
//     experiment, and only once. A conversion with no prior exposure is an
//     orphan: it is quarantined for debugging and counted in neither the
//     numerator nor the denominator. Orphans are never backfilled into
//     exposures, because that would hide instrumentation bugs and drag
//     conversion rates down unevenly.
//   - The variant credited for a conversion is the variant stored at first
//     exposure, not a variant re-derived later. Allocation can change
//     during a ramp, and the treatment a user actually saw is the fact
//     that matters.
package store

import (
	"errors"
	"fmt"
	"sync"
)

var (
	ErrEmptyExperiment = errors.New("store: experiment must not be empty")
	ErrEmptyUser       = errors.New("store: user must not be empty")
	ErrEmptyVariant    = errors.New("store: variant must not be empty")
)

// Counts holds unique-user counts for one experiment, keyed by variant.
type Counts struct {
	Exposures   map[string]int
	Conversions map[string]int
	// OrphanConversions is the number of unique users whose conversion
	// arrived with no prior exposure. It is a debugging signal for broken
	// instrumentation, never an input to results.
	OrphanConversions int
}

// Store is the interface the HTTP handlers depend on. It is defined by
// what the handlers need, so a persistent implementation can replace the
// in-memory one without handler changes, and handler tests can run
// against a fake with no infrastructure.
type Store interface {
	// RecordExposure records a user's first exposure to an experiment in
	// the given variant. It reports whether this call was the first
	// exposure; repeats report false and change nothing.
	RecordExposure(experiment, user, variant string) (recorded bool, err error)
	// RecordConversion records a conversion for a user already exposed to
	// the experiment. It reports whether the conversion counted. Orphan
	// and duplicate conversions report false.
	RecordConversion(experiment, user string) (counted bool, err error)
	// Counts returns unique-user exposure and conversion counts by variant
	// for an experiment.
	Counts(experiment string) Counts
}

// MemoryStore is an in-memory Store. All state lives behind one mutex in
// one struct, always used by pointer: copying a mutex copies its state
// and silently breaks the protection. Data resets on restart, which is
// the stated tradeoff of this implementation; the Store interface is
// where a persistent implementation slots in.
type MemoryStore struct {
	mu sync.RWMutex
	// exposures maps experiment -> user -> variant at first exposure.
	exposures map[string]map[string]string
	// conversions maps experiment -> set of converted users.
	conversions map[string]map[string]struct{}
	// orphans maps experiment -> set of users with orphan conversions.
	orphans map[string]map[string]struct{}
}

// NewMemoryStore returns an empty in-memory store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		exposures:   make(map[string]map[string]string),
		conversions: make(map[string]map[string]struct{}),
		orphans:     make(map[string]map[string]struct{}),
	}
}

func validate(experiment, user string) error {
	if experiment == "" {
		return ErrEmptyExperiment
	}
	if user == "" {
		return ErrEmptyUser
	}
	return nil
}

// RecordExposure implements Store. The check for an existing exposure and
// the insert happen under one lock hold, so concurrent duplicate
// exposures cannot both count.
func (s *MemoryStore) RecordExposure(experiment, user, variant string) (bool, error) {
	if err := validate(experiment, user); err != nil {
		return false, err
	}
	if variant == "" {
		return false, ErrEmptyVariant
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	users, ok := s.exposures[experiment]
	if !ok {
		users = make(map[string]string)
		s.exposures[experiment] = users
	}
	if _, seen := users[user]; seen {
		return false, nil
	}
	users[user] = variant
	return true, nil
}

// RecordConversion implements Store.
func (s *MemoryStore) RecordConversion(experiment, user string) (bool, error) {
	if err := validate(experiment, user); err != nil {
		return false, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exposed := s.exposures[experiment][user]; !exposed {
		// Orphan: quarantine for debugging, count nowhere. A conversion
		// that arrives before its exposure is never counted, even if the
		// exposure lands later; the rule stays simple and auditable.
		users, ok := s.orphans[experiment]
		if !ok {
			users = make(map[string]struct{})
			s.orphans[experiment] = users
		}
		users[user] = struct{}{}
		return false, nil
	}

	users, ok := s.conversions[experiment]
	if !ok {
		users = make(map[string]struct{})
		s.conversions[experiment] = users
	}
	if _, seen := users[user]; seen {
		return false, nil
	}
	users[user] = struct{}{}
	return true, nil
}

// Counts implements Store. It returns fresh maps, so callers cannot mutate
// store state through the result.
func (s *MemoryStore) Counts(experiment string) Counts {
	s.mu.RLock()
	defer s.mu.RUnlock()

	counts := Counts{
		Exposures:         make(map[string]int),
		Conversions:       make(map[string]int),
		OrphanConversions: len(s.orphans[experiment]),
	}
	for _, variant := range s.exposures[experiment] {
		counts.Exposures[variant]++
	}
	for user := range s.conversions[experiment] {
		// Credit the variant stored at first exposure. The exposure is
		// guaranteed present: conversions only record for exposed users.
		variant := s.exposures[experiment][user]
		counts.Conversions[variant]++
	}
	return counts
}

// String renders counts for logs and debugging.
func (c Counts) String() string {
	return fmt.Sprintf("exposures=%v conversions=%v orphans=%d",
		c.Exposures, c.Conversions, c.OrphanConversions)
}
