// Package stats computes experiment readouts: per-variant conversion
// rates, lift, and a two-proportion z-test.
//
// The test answers one question: if both variants truly converted at
// the same rate (the null hypothesis), how surprising is the observed
// gap? The p-value is the probability, under that null, of a gap at
// least this large in either direction. It is not the probability that
// one variant is better.
//
// Two limits are stated rather than hidden. First, the z-test uses a
// normal approximation that only holds with enough data, so below
// MinExposures per variant the result is flagged insufficient and never
// called significant. Second, this is a fixed-horizon test: checking
// repeatedly and stopping at the first p below Alpha (peeking) inflates
// the false-positive rate well above Alpha. Read once at a sample size
// chosen in advance, or use a sequential method.
package stats

import "math"

// Alpha is the significance threshold: results with a two-tailed
// p-value below Alpha are called significant, provided the data is
// sufficient.
const Alpha = 0.05

// MinExposures is the minimum exposures per variant before a
// significance call is made. Below it, counts and rates are still
// reported, but Significant is always false.
const MinExposures = 30

// Variant holds the deduplicated counts for one variant: unique exposed
// users and unique converted users among them.
type Variant struct {
	Exposures   int
	Conversions int
}

// Rate returns conversions per exposure, or 0 with no exposures.
func (v Variant) Rate() float64 {
	if v.Exposures <= 0 {
		return 0
	}
	return float64(v.Conversions) / float64(v.Exposures)
}

// Result is the readout comparing variant B against variant A.
type Result struct {
	RateA float64
	RateB float64

	// AbsoluteDifference is RateB minus RateA, in proportion points.
	AbsoluteDifference float64

	// RelativeLift is (RateB-RateA)/RateA. It is nil when RateA is 0,
	// where relative lift is undefined rather than infinite.
	RelativeLift *float64

	// ZScore is the observed difference divided by its standard error
	// under the null: the gap measured in units of noise.
	ZScore float64

	// PValue is the two-tailed probability, under the null of equal
	// rates, of a gap at least this large in either direction.
	PValue float64

	// SufficientData reports whether both variants reached
	// MinExposures. Significant is only ever true when it is.
	SufficientData bool
	Significant    bool

	// Note explains a withheld significance call, when there is one.
	Note string
}

// Compare runs the two-proportion z-test of b against a.
//
// The standard error uses the pooled conversion rate from both variants
// combined. That is deliberate: the p-value is computed in the world
// where the null hypothesis holds and both groups draw from one
// underlying proportion, so the best estimate of that proportion uses
// all the data.
func Compare(a, b Variant) Result {
	r := Result{
		RateA:              a.Rate(),
		RateB:              b.Rate(),
		AbsoluteDifference: b.Rate() - a.Rate(),
		PValue:             1,
	}
	if r.RateA > 0 {
		lift := r.AbsoluteDifference / r.RateA
		r.RelativeLift = &lift
	}

	r.SufficientData = a.Exposures >= MinExposures && b.Exposures >= MinExposures
	if !r.SufficientData {
		r.Note = "insufficient data: significance requires at least 30 exposures per variant"
	}

	if a.Exposures <= 0 || b.Exposures <= 0 {
		return r
	}

	pooled := float64(a.Conversions+b.Conversions) / float64(a.Exposures+b.Exposures)
	se := math.Sqrt(pooled * (1 - pooled) * (1/float64(a.Exposures) + 1/float64(b.Exposures)))
	if se == 0 {
		// Both variants converted everyone or no one. There is no
		// observed variation to test, so the gap is zero by
		// construction and the result is never significant.
		return r
	}

	r.ZScore = r.AbsoluteDifference / se
	r.PValue = math.Erfc(math.Abs(r.ZScore) / math.Sqrt2)
	r.Significant = r.SufficientData && r.PValue < Alpha
	return r
}
