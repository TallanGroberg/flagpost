package store

import (
	"errors"
	"fmt"
	"sync"
	"testing"
)

// Repeat exposures for one user count once. Counting all five would treat
// one person as five independent observations.
func TestExposureDedupes(t *testing.T) {
	s := NewMemoryStore()
	for i := 0; i < 5; i++ {
		recorded, err := s.RecordExposure("onboarding", "user-1", "B")
		if err != nil {
			t.Fatalf("RecordExposure call %d: %v", i, err)
		}
		if want := i == 0; recorded != want {
			t.Errorf("call %d recorded = %v, want %v", i, recorded, want)
		}
	}
	counts := s.Counts("onboarding")
	if counts.Exposures["B"] != 1 {
		t.Errorf("exposures B = %d, want 1 (%s)", counts.Exposures["B"], counts)
	}
}

// A conversion with no prior exposure is an orphan: counted in neither
// numerator nor denominator, visible only as a debugging signal. It stays
// uncounted even if the exposure arrives afterward.
func TestOrphanConversionNeverCounts(t *testing.T) {
	s := NewMemoryStore()

	counted, err := s.RecordConversion("onboarding", "user-1")
	if err != nil {
		t.Fatalf("RecordConversion: %v", err)
	}
	if counted {
		t.Error("orphan conversion counted, want not counted")
	}

	if _, err := s.RecordExposure("onboarding", "user-1", "B"); err != nil {
		t.Fatalf("RecordExposure: %v", err)
	}
	counts := s.Counts("onboarding")
	if counts.Conversions["B"] != 0 {
		t.Errorf("conversions B = %d, want 0 (%s)", counts.Conversions["B"], counts)
	}
	if counts.OrphanConversions != 1 {
		t.Errorf("orphans = %d, want 1 (%s)", counts.OrphanConversions, counts)
	}

	// A fresh conversion after exposure counts normally.
	counted, err = s.RecordConversion("onboarding", "user-1")
	if err != nil {
		t.Fatalf("RecordConversion after exposure: %v", err)
	}
	if !counted {
		t.Error("conversion after exposure not counted, want counted")
	}
}

func TestConversionDedupesAndCreditsExposureVariant(t *testing.T) {
	s := NewMemoryStore()
	if _, err := s.RecordExposure("onboarding", "user-1", "A"); err != nil {
		t.Fatalf("RecordExposure: %v", err)
	}
	// A repeat exposure claiming a different variant changes nothing: the
	// variant at first exposure is the treatment the user saw.
	if _, err := s.RecordExposure("onboarding", "user-1", "B"); err != nil {
		t.Fatalf("RecordExposure repeat: %v", err)
	}
	for i := 0; i < 3; i++ {
		counted, err := s.RecordConversion("onboarding", "user-1")
		if err != nil {
			t.Fatalf("RecordConversion call %d: %v", i, err)
		}
		if want := i == 0; counted != want {
			t.Errorf("call %d counted = %v, want %v", i, counted, want)
		}
	}
	counts := s.Counts("onboarding")
	if counts.Exposures["A"] != 1 || counts.Exposures["B"] != 0 {
		t.Errorf("exposures = %v, want A=1 B=0", counts.Exposures)
	}
	if counts.Conversions["A"] != 1 || counts.Conversions["B"] != 0 {
		t.Errorf("conversions = %v, want A=1 B=0", counts.Conversions)
	}
}

func TestCountsAreIsolatedByExperiment(t *testing.T) {
	s := NewMemoryStore()
	if _, err := s.RecordExposure("onboarding", "user-1", "B"); err != nil {
		t.Fatalf("RecordExposure onboarding: %v", err)
	}
	if _, err := s.RecordExposure("pricing", "user-1", "A"); err != nil {
		t.Fatalf("RecordExposure pricing: %v", err)
	}
	if got := s.Counts("onboarding").Exposures["B"]; got != 1 {
		t.Errorf("onboarding exposures B = %d, want 1", got)
	}
	if got := s.Counts("pricing").Exposures["A"]; got != 1 {
		t.Errorf("pricing exposures A = %d, want 1", got)
	}
	if got := s.Counts("unknown").Exposures; len(got) != 0 {
		t.Errorf("unknown experiment exposures = %v, want empty", got)
	}
}

// Concurrent writers must not race, crash, or double-count. Run with
// go test -race: unsynchronized map access is a fatal runtime error in
// Go, not a recoverable panic.
func TestConcurrentRecording(t *testing.T) {
	s := NewMemoryStore()
	const users = 1000
	var wg sync.WaitGroup
	for i := 0; i < users; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			user := fmt.Sprintf("user-%d", i)
			variant := "A"
			if i%2 == 0 {
				variant = "B"
			}
			// Every goroutine also records a duplicate exposure for
			// user-0, racing the check-then-insert path.
			if _, err := s.RecordExposure("onboarding", "user-0", "B"); err != nil {
				t.Errorf("RecordExposure duplicate: %v", err)
			}
			if _, err := s.RecordExposure("onboarding", user, variant); err != nil {
				t.Errorf("RecordExposure %s: %v", user, err)
			}
			if _, err := s.RecordConversion("onboarding", user); err != nil {
				t.Errorf("RecordConversion %s: %v", user, err)
			}
		}(i)
	}
	wg.Wait()

	counts := s.Counts("onboarding")
	totalExposures := counts.Exposures["A"] + counts.Exposures["B"]
	if totalExposures != users {
		t.Errorf("total exposures = %d, want %d (%s)", totalExposures, users, counts)
	}
	totalConversions := counts.Conversions["A"] + counts.Conversions["B"]
	if totalConversions != users {
		t.Errorf("total conversions = %d, want %d (%s)", totalConversions, users, counts)
	}
}

func TestValidation(t *testing.T) {
	s := NewMemoryStore()
	tests := []struct {
		name string
		call func() error
		want error
	}{
		{"exposure empty experiment", func() error {
			_, err := s.RecordExposure("", "user-1", "A")
			return err
		}, ErrEmptyExperiment},
		{"exposure empty user", func() error {
			_, err := s.RecordExposure("onboarding", "", "A")
			return err
		}, ErrEmptyUser},
		{"exposure empty variant", func() error {
			_, err := s.RecordExposure("onboarding", "user-1", "")
			return err
		}, ErrEmptyVariant},
		{"conversion empty experiment", func() error {
			_, err := s.RecordConversion("", "user-1")
			return err
		}, ErrEmptyExperiment},
		{"conversion empty user", func() error {
			_, err := s.RecordConversion("onboarding", "")
			return err
		}, ErrEmptyUser},
	}
	for _, tt := range tests {
		if err := tt.call(); !errors.Is(err, tt.want) {
			t.Errorf("%s error = %v, want %v", tt.name, err, tt.want)
		}
	}
}
