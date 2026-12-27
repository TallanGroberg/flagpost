// Package httpapi exposes Flagpost over HTTP.
//
// The handlers are thin: validate the request, call the assign, store,
// and stats packages, render JSON. Two rules from the design carry the
// correctness weight. The client never states facts the experiment
// depends on: the variant is always derived server-side from the hash,
// and the allocation is server configuration, never a request
// parameter, so no caller can assign users differently from another.
// And event ingestion is safe to retry: the store dedupes exposures and
// conversions, so a client that times out and resends gets a clean 200
// with recorded=false instead of double-counting.
package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/TallanGroberg/flagpost/internal/assign"
	"github.com/TallanGroberg/flagpost/internal/stats"
	"github.com/TallanGroberg/flagpost/internal/store"
)

// Server holds the handler dependencies. AllocationBP is the share of
// users assigned to variant B, in basis points (5000 is a 50/50 split).
// It is configuration set by the operator at startup, deliberately not
// something a request can supply.
type Server struct {
	store        store.Store
	allocationBP int
}

// New builds a Server. The allocation is validated once here so a bad
// value fails at startup instead of on the first request.
func New(s store.Store, allocationBP int) (*Server, error) {
	if _, err := assign.VariantForBucket(0, allocationBP); err != nil {
		return nil, err
	}
	return &Server{store: s, allocationBP: allocationBP}, nil
}

// Handler returns the routed HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /assign", s.handleAssign)
	mux.HandleFunc("POST /events", s.handleEvents)
	mux.HandleFunc("GET /results", s.handleResults)
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	return mux
}

type assignResponse struct {
	Experiment string `json:"experiment"`
	User       string `json:"user"`
	Variant    string `json:"variant"`
	Bucket     int    `json:"bucket"`
}

func (s *Server) handleAssign(w http.ResponseWriter, r *http.Request) {
	experiment := r.URL.Query().Get("experiment")
	user := r.URL.Query().Get("user")
	variant, bucket, err := assign.Assign(experiment, user, s.allocationBP)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, assignResponse{
		Experiment: experiment,
		User:       user,
		Variant:    variant,
		Bucket:     bucket,
	})
}

type eventRequest struct {
	Experiment string `json:"experiment"`
	User       string `json:"user"`
	Type       string `json:"type"` // "exposure" or "conversion"
}

type eventResponse struct {
	Experiment string `json:"experiment"`
	User       string `json:"user"`
	Type       string `json:"type"`
	// Variant is the server-derived variant for exposures. It is
	// omitted for conversions, where the credited variant is the one
	// stored at first exposure, not a value derived now.
	Variant string `json:"variant,omitempty"`
	// Recorded reports whether this call changed the counts. A retry
	// of an already-recorded event returns 200 with Recorded false.
	Recorded bool `json:"recorded"`
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	var req eventRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if req.Experiment == "" || req.User == "" {
		writeError(w, http.StatusBadRequest, "experiment and user are required")
		return
	}

	switch req.Type {
	case "exposure":
		// The variant is derived here, never accepted from the client.
		// A client-sent variant would be a second source of truth that
		// cannot be verified.
		variant, _, err := assign.Assign(req.Experiment, req.User, s.allocationBP)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		recorded, err := s.store.RecordExposure(req.Experiment, req.User, variant)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		status := http.StatusOK
		if recorded {
			status = http.StatusCreated
		}
		writeJSON(w, status, eventResponse{
			Experiment: req.Experiment,
			User:       req.User,
			Type:       req.Type,
			Variant:    variant,
			Recorded:   recorded,
		})
	case "conversion":
		counted, err := s.store.RecordConversion(req.Experiment, req.User)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		// A conversion with no prior exposure is quarantined by the
		// store and reports counted=false. It is not an error: the
		// request was well formed, and retrying will not change the
		// answer.
		status := http.StatusOK
		if counted {
			status = http.StatusCreated
		}
		writeJSON(w, status, eventResponse{
			Experiment: req.Experiment,
			User:       req.User,
			Type:       req.Type,
			Recorded:   counted,
		})
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown event type %q: want exposure or conversion", req.Type))
	}
}

type variantResult struct {
	Exposures   int     `json:"exposures"`
	Conversions int     `json:"conversions"`
	Rate        float64 `json:"rate"`
}

type resultsResponse struct {
	Experiment         string        `json:"experiment"`
	A                  variantResult `json:"a"`
	B                  variantResult `json:"b"`
	AbsoluteDifference float64       `json:"absolute_difference"`
	RelativeLift       *float64      `json:"relative_lift"`
	ZScore             float64       `json:"z_score"`
	PValue             float64       `json:"p_value"`
	SufficientData     bool          `json:"sufficient_data"`
	Significant        bool          `json:"significant"`
	OrphanConversions  int           `json:"orphan_conversions"`
	Note               string        `json:"note,omitempty"`
}

func (s *Server) handleResults(w http.ResponseWriter, r *http.Request) {
	experiment := r.URL.Query().Get("experiment")
	if experiment == "" {
		writeError(w, http.StatusBadRequest, "experiment is required")
		return
	}
	// There is no experiment registry: experiments exist implicitly
	// once events arrive. An unknown experiment and a real one with no
	// data yet are indistinguishable, so both return 200 with zero
	// counts and the insufficient-data note rather than a 404 the
	// server cannot honestly support.
	counts := s.store.Counts(experiment)
	a := stats.Variant{
		Exposures:   counts.Exposures[assign.VariantA],
		Conversions: counts.Conversions[assign.VariantA],
	}
	b := stats.Variant{
		Exposures:   counts.Exposures[assign.VariantB],
		Conversions: counts.Conversions[assign.VariantB],
	}
	res := stats.Compare(a, b)
	writeJSON(w, http.StatusOK, resultsResponse{
		Experiment:         experiment,
		A:                  variantResult{a.Exposures, a.Conversions, res.RateA},
		B:                  variantResult{b.Exposures, b.Conversions, res.RateB},
		AbsoluteDifference: res.AbsoluteDifference,
		RelativeLift:       res.RelativeLift,
		ZScore:             res.ZScore,
		PValue:             res.PValue,
		SufficientData:     res.SufficientData,
		Significant:        res.Significant,
		OrphanConversions:  counts.OrphanConversions,
		Note:               res.Note,
	})
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintln(w, "ok")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
