package assign

import (
	"errors"
	"fmt"
	"testing"
)

// The same user same variant for consistency

func TestAssignStable(t *testing.T) {
	wantVariant, wantBucket, err := Assign("onboarding", "user-123", 5000)
	if err != nil {
		t.Fatalf("Assign: %v", err)
	}
	for i := 0; i < 1000; i++ {
		variant, bucket, err := Assign("onboarding", "user-123", 5000)
		if err != nil {
			t.Fatalf("Assign call %d: %v", i, err)
		}
		if variant != wantVariant || bucket != wantBucket {
			t.Fatalf("call %d: got (%s, %d), want (%s, %d)", i, variant, bucket, wantVariant, wantBucket)
		}
	}
}

// SHA is important since an improper avalanche would not throw an error

func TestDistribution(t *testing.T) {
	tests := []struct {
		allocationBP int
		wantFraction float64
		tolerance    float64
	}{
		{5000, 0.50, 0.01},
		{1000, 0.10, 0.01},
		{9000, 0.90, 0.01},
	}
	const users = 100000
	for _, tt := range tests {
		t.Run(fmt.Sprintf("allocation_%d", tt.allocationBP), func(t *testing.T) {
			inB := 0
			for i := 0; i < users; i++ {
				variant, _, err := Assign("onboarding", fmt.Sprintf("user-%d", i), tt.allocationBP)
				if err != nil {
					t.Fatalf("Assign user %d: %v", i, err)
				}
				if variant == VariantB {
					inB++
				}
			}
			got := float64(inB) / users
			if got < tt.wantFraction-tt.tolerance || got > tt.wantFraction+tt.tolerance {
				t.Errorf("fraction in B = %.4f, want %.2f +/- %.2f", got, tt.wantFraction, tt.tolerance)
			}
		})
	}
}

// The same user must not be forced into the same variant in every
// experiment. Including the experiment name in the hash is what makes
// experiments independent; without it, one cohort is always first in
// treatment.
func TestIndependentAcrossExperiments(t *testing.T) {
	same := 0
	const users = 10000
	for i := 0; i < users; i++ {
		user := fmt.Sprintf("user-%d", i)
		first, _, err := Assign("onboarding", user, 5000)
		if err != nil {
			t.Fatalf("Assign onboarding %s: %v", user, err)
		}
		second, _, err := Assign("pricing", user, 5000)
		if err != nil {
			t.Fatalf("Assign pricing %s: %v", user, err)
		}
		if first == second {
			same++
		}
	}
	// Independent coin flips agree about half the time. Agreement near
	// 100% would mean the experiment name is not affecting assignment.
	fraction := float64(same) / users
	if fraction < 0.45 || fraction > 0.55 {
		t.Errorf("same-variant fraction across experiments = %.4f, want about 0.50", fraction)
	}
}

// Ramps must be monotonic: widening the treatment allocation may move
// users from A to B, but never from B back to A.
func TestRampMonotonic(t *testing.T) {
	allocations := []int{0, 100, 1000, 2500, 5000, 7500, 10000}
	for i := 0; i < 10000; i++ {
		user := fmt.Sprintf("user-%d", i)
		wasB := false
		for _, allocation := range allocations {
			variant, _, err := Assign("onboarding", user, allocation)
			if err != nil {
				t.Fatalf("Assign %s at %d: %v", user, allocation, err)
			}
			if wasB && variant != VariantB {
				t.Fatalf("user %s left B when allocation widened to %d", user, allocation)
			}
			wasB = variant == VariantB
		}
	}
}

func TestVariantForBucket(t *testing.T) {
	tests := []struct {
		bucket       int
		allocationBP int
		want         string
		wantErr      error
	}{
		{0, 5000, VariantB, nil},
		{4999, 5000, VariantB, nil},
		{5000, 5000, VariantA, nil},
		{9999, 5000, VariantA, nil},
		{0, 0, VariantA, nil},        // kill switch: nobody in B
		{9999, 10000, VariantB, nil}, // full rollout: everybody in B
		{-1, 5000, "", ErrInvalidBucket},
		{10000, 5000, "", ErrInvalidBucket},
		{0, -1, "", ErrInvalidAllocation},
		{0, 10001, "", ErrInvalidAllocation},
	}
	for _, tt := range tests {
		got, err := VariantForBucket(tt.bucket, tt.allocationBP)
		if tt.wantErr != nil {
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("VariantForBucket(%d, %d) error = %v, want %v", tt.bucket, tt.allocationBP, err, tt.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("VariantForBucket(%d, %d): %v", tt.bucket, tt.allocationBP, err)
		}
		if got != tt.want {
			t.Errorf("VariantForBucket(%d, %d) = %s, want %s", tt.bucket, tt.allocationBP, got, tt.want)
		}
	}
}

func TestAssignValidation(t *testing.T) {
	tests := []struct {
		experiment string
		user       string
		wantErr    error
	}{
		{"", "user-1", ErrEmptyExperiment},
		{"onboarding", "", ErrEmptyUser},
	}
	for _, tt := range tests {
		if _, _, err := Assign(tt.experiment, tt.user, 5000); !errors.Is(err, tt.wantErr) {
			t.Errorf("Assign(%q, %q) error = %v, want %v", tt.experiment, tt.user, err, tt.wantErr)
		}
	}
}
