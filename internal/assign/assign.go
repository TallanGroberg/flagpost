// Package assign deterministically assigns users to experiment variants.
//
// Assignment is a pure function of the experiment name and the user ID.
// Nothing is stored, so every server instance returns the same variant for
// the same user, on every device, across restarts. Including the experiment
// name in the hash re-randomizes each experiment independently, so the same
// cohort is not in treatment for every experiment.
package assign

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

// BucketSpace is the number of buckets users are hashed into. A bucket
// space, rather than a direct modulo 2, is what makes uneven splits,
// additional variants, and staged rollouts possible: widening a variant's
// bucket range never moves a user who is already in it, so ramps are
// monotonic and nobody flips variants mid-experiment.
const BucketSpace = 10000

// Variant names. A is the control, B is the treatment.
const (
	VariantA = "A"
	VariantB = "B"
)

var (
	ErrEmptyExperiment   = errors.New("assign: experiment must not be empty")
	ErrEmptyUser         = errors.New("assign: user must not be empty")
	ErrInvalidAllocation = errors.New("assign: allocation must be between 0 and 10000 basis points")
	ErrInvalidBucket     = errors.New("assign: bucket must be between 0 and 9999")
)

// Bucket returns the bucket, in [0, BucketSpace), that a user falls into
// for an experiment.
//
// The hash is SHA-256 over "experiment:user". SHA-256 is fast enough that
// its cost is irrelevant next to network latency on a server endpoint, and
// its avalanche is important since keys share the experiment prefix and
// differ only in the user suffix, which is the input
// shape where weaker hashes can cluster buckets and silently bias splits.
func Bucket(experiment, user string) (int, error) {
	if experiment == "" {
		return 0, ErrEmptyExperiment
	}
	if user == "" {
		return 0, ErrEmptyUser
	}
	sum := sha256.Sum256([]byte(experiment + ":" + user))
	n := binary.BigEndian.Uint64(sum[:8])
	return int(n % BucketSpace), nil
}

// VariantForBucket maps a bucket to a variant given the treatment
// allocation in basis points (10000 basis points is 100%). Buckets below
// the allocation get B, the rest get A. Because the boundary only moves
// outward as allocation grows, increasing allocation never moves a user
// out of B.
func VariantForBucket(bucket, allocationBP int) (string, error) {
	if bucket < 0 || bucket >= BucketSpace {
		return "", fmt.Errorf("%w: got %d", ErrInvalidBucket, bucket)
	}
	if allocationBP < 0 || allocationBP > BucketSpace {
		return "", fmt.Errorf("%w: got %d", ErrInvalidAllocation, allocationBP)
	}
	if bucket < allocationBP {
		return VariantB, nil
	}
	return VariantA, nil
}

// Assign returns the variant and bucket for a user in an experiment at the
// given treatment allocation in basis points. A 50/50 split is 5000.
func Assign(experiment, user string, allocationBP int) (variant string, bucket int, err error) {
	bucket, err = Bucket(experiment, user)
	if err != nil {
		return "", 0, err
	}
	variant, err = VariantForBucket(bucket, allocationBP)
	if err != nil {
		return "", 0, err
	}
	return variant, bucket, nil
}
