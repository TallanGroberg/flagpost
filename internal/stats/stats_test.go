package stats

import (
	"math"
	"testing"
)

func approx(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %v, want %v within %v", name, got, want, tol)
	}
}

// The running example from the design discussion: 9.4% versus 12.1%.
// At 1,000 users per variant the gap is about 1.95 standard errors,
// just short of significance. At 10,000 per variant the same percentages
// are conclusive. Percentages alone cannot tell those worlds apart.
func TestSameRatesDifferentSampleSizes(t *testing.T) {
	borderline := Compare(Variant{1000, 94}, Variant{1000, 121})
	approx(t, "RateA", borderline.RateA, 0.094, 1e-9)
	approx(t, "RateB", borderline.RateB, 0.121, 1e-9)
	approx(t, "ZScore", borderline.ZScore, 1.949, 0.001)
	approx(t, "PValue", borderline.PValue, 0.0513, 0.0005)
	if borderline.Significant {
		t.Error("p=0.0513 at n=1000 must not be significant")
	}
	if !borderline.SufficientData {
		t.Error("n=1000 per variant is sufficient data")
	}

	conclusive := Compare(Variant{10000, 940}, Variant{10000, 1210})
	approx(t, "ZScore", conclusive.ZScore, 6.164, 0.001)
	if conclusive.PValue > 1e-8 {
		t.Errorf("PValue = %v, want below 1e-8", conclusive.PValue)
	}
	if !conclusive.Significant {
		t.Error("same rates at n=10000 must be significant")
	}
}

func TestIdenticalRates(t *testing.T) {
	r := Compare(Variant{500, 50}, Variant{500, 50})
	if r.ZScore != 0 || r.PValue != 1 {
		t.Errorf("identical rates: z=%v p=%v, want z=0 p=1", r.ZScore, r.PValue)
	}
	if r.Significant {
		t.Error("identical rates must not be significant")
	}
	if r.RelativeLift == nil || *r.RelativeLift != 0 {
		t.Errorf("RelativeLift = %v, want 0", r.RelativeLift)
	}
}

// Below MinExposures the counts and rates are facts and are reported,
// but the significance call is withheld: at 1 versus 3 conversions the
// normal approximation behind the z-test does not hold.
func TestSmallSampleGuard(t *testing.T) {
	r := Compare(Variant{12, 1}, Variant{11, 3})
	approx(t, "RateA", r.RateA, 1.0/12, 1e-9)
	approx(t, "RateB", r.RateB, 3.0/11, 1e-9)
	if r.SufficientData {
		t.Error("12 and 11 exposures must be insufficient")
	}
	if r.Significant {
		t.Error("insufficient data must never be significant")
	}
	if r.Note == "" {
		t.Error("withheld significance call must carry an explanatory note")
	}
}

func TestRelativeLift(t *testing.T) {
	r := Compare(Variant{1000, 100}, Variant{1000, 125})
	if r.RelativeLift == nil {
		t.Fatal("RelativeLift is nil with a nonzero baseline")
	}
	approx(t, "RelativeLift", *r.RelativeLift, 0.25, 1e-9)
	approx(t, "AbsoluteDifference", r.AbsoluteDifference, 0.025, 1e-9)
}

// A zero baseline makes relative lift undefined, not infinite. The
// result reports nil so JSON renders null instead of a fabricated
// number.
func TestZeroBaselineLiftIsNil(t *testing.T) {
	r := Compare(Variant{1000, 0}, Variant{1000, 25})
	if r.RelativeLift != nil {
		t.Errorf("RelativeLift = %v, want nil for zero baseline", *r.RelativeLift)
	}
	if !r.Significant {
		t.Error("0 versus 25 conversions at n=1000 should be significant")
	}
}

func TestDegenerateCounts(t *testing.T) {
	cases := []struct {
		name string
		a, b Variant
	}{
		{"no exposures", Variant{0, 0}, Variant{0, 0}},
		{"one side empty", Variant{0, 0}, Variant{100, 10}},
		{"nobody converted", Variant{100, 0}, Variant{100, 0}},
		{"everybody converted", Variant{100, 100}, Variant{100, 100}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := Compare(tc.a, tc.b)
			if r.Significant {
				t.Error("degenerate counts must not be significant")
			}
			if r.PValue != 1 || r.ZScore != 0 {
				t.Errorf("z=%v p=%v, want z=0 p=1", r.ZScore, r.PValue)
			}
			if math.IsNaN(r.RateA) || math.IsNaN(r.RateB) || math.IsNaN(r.PValue) {
				t.Error("result must never contain NaN")
			}
		})
	}
}

// The sign of the z-score follows B minus A, so a worse treatment
// reports a negative z with the same two-tailed p-value.
func TestNegativeEffect(t *testing.T) {
	r := Compare(Variant{10000, 1210}, Variant{10000, 940})
	if r.ZScore >= 0 {
		t.Errorf("ZScore = %v, want negative when B is worse", r.ZScore)
	}
	if !r.Significant {
		t.Error("a large negative effect is still significant, two-tailed")
	}
}
