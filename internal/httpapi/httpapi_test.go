package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TallanGroberg/flagpost/internal/store"
)

// Handler tests call the handler as a regular function through
// httptest: no listening socket, no network, and the Store interface
// lets each test hand in a fresh in-memory store. The same tests would
// run unchanged against a fake store or, later, a persistent one.

func newTestServer(t *testing.T) http.Handler {
	t.Helper()
	srv, err := New(store.NewMemoryStore(), 5000)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return srv.Handler()
}

func do(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestAssign(t *testing.T) {
	h := newTestServer(t)

	rec := do(t, h, "GET", "/assign?experiment=onboarding&user=123", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
	}
	var resp assignResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Variant != "A" && resp.Variant != "B" {
		t.Errorf("variant = %q, want A or B", resp.Variant)
	}
	if resp.Bucket < 0 || resp.Bucket > 9999 {
		t.Errorf("bucket = %d, want in [0, 9999]", resp.Bucket)
	}

	// Assignment is deterministic: the same request returns the same
	// variant and bucket every time.
	rec2 := do(t, h, "GET", "/assign?experiment=onboarding&user=123", "")
	var resp2 assignResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp != resp2 {
		t.Errorf("repeat assign = %+v, want %+v", resp2, resp)
	}
}

func TestAssignValidation(t *testing.T) {
	h := newTestServer(t)
	for _, target := range []string{
		"/assign?experiment=onboarding", // missing user
		"/assign?user=123",              // missing experiment
		"/assign",                       // missing both
	} {
		rec := do(t, h, "GET", target, "")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s: status = %d, want 400", target, rec.Code)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] == "" {
			t.Errorf("GET %s: body = %s, want JSON error", target, rec.Body)
		}
	}
}

// A retried exposure resolves cleanly: first POST creates (201), the
// identical retry reports recorded=false (200) and changes nothing.
func TestExposureRetryIsIdempotent(t *testing.T) {
	h := newTestServer(t)
	body := `{"experiment":"onboarding","user":"123","type":"exposure"}`

	first := do(t, h, "POST", "/events", body)
	if first.Code != http.StatusCreated {
		t.Fatalf("first exposure status = %d, want 201; body %s", first.Code, first.Body)
	}
	var firstResp eventResponse
	if err := json.Unmarshal(first.Body.Bytes(), &firstResp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !firstResp.Recorded || (firstResp.Variant != "A" && firstResp.Variant != "B") {
		t.Errorf("first exposure = %+v, want recorded with a variant", firstResp)
	}

	retry := do(t, h, "POST", "/events", body)
	if retry.Code != http.StatusOK {
		t.Fatalf("retry status = %d, want 200; body %s", retry.Code, retry.Body)
	}
	var retryResp eventResponse
	if err := json.Unmarshal(retry.Body.Bytes(), &retryResp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if retryResp.Recorded {
		t.Error("retry must report recorded=false")
	}
	if retryResp.Variant != firstResp.Variant {
		t.Errorf("retry variant = %q, want %q", retryResp.Variant, firstResp.Variant)
	}
}

func TestConversionFlow(t *testing.T) {
	h := newTestServer(t)

	// Orphan conversion: no prior exposure. Well-formed request, so
	// 200 with recorded=false, and it lands in orphan_conversions.
	orphan := do(t, h, "POST", "/events", `{"experiment":"onboarding","user":"ghost","type":"conversion"}`)
	if orphan.Code != http.StatusOK {
		t.Fatalf("orphan status = %d, want 200; body %s", orphan.Code, orphan.Body)
	}
	var orphanResp eventResponse
	if err := json.Unmarshal(orphan.Body.Bytes(), &orphanResp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if orphanResp.Recorded {
		t.Error("orphan conversion must not be recorded")
	}

	do(t, h, "POST", "/events", `{"experiment":"onboarding","user":"123","type":"exposure"}`)
	conv := do(t, h, "POST", "/events", `{"experiment":"onboarding","user":"123","type":"conversion"}`)
	if conv.Code != http.StatusCreated {
		t.Fatalf("conversion status = %d, want 201; body %s", conv.Code, conv.Body)
	}
	dup := do(t, h, "POST", "/events", `{"experiment":"onboarding","user":"123","type":"conversion"}`)
	if dup.Code != http.StatusOK {
		t.Fatalf("duplicate conversion status = %d, want 200", dup.Code)
	}
}

func TestEventValidation(t *testing.T) {
	h := newTestServer(t)
	for _, body := range []string{
		`{not json`,
		`{"experiment":"onboarding","user":"123","type":"click"}`,
		`{"experiment":"onboarding","type":"exposure"}`,
		`{"user":"123","type":"exposure"}`,
		// A client-sent variant is an unknown field and is rejected:
		// the server derives the variant, always.
		`{"experiment":"onboarding","user":"123","type":"exposure","variant":"B"}`,
	} {
		rec := do(t, h, "POST", "/events", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("POST %s: status = %d, want 400; body %s", body, rec.Code, rec.Body)
		}
	}
}

// Unknown experiment and empty experiment are indistinguishable without
// a registry, so results returns 200 with zero counts and the
// insufficient-data note instead of a 404.
func TestResultsUnknownExperiment(t *testing.T) {
	h := newTestServer(t)
	rec := do(t, h, "GET", "/results?experiment=never-heard-of-it", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
	}
	var resp resultsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.A.Exposures != 0 || resp.B.Exposures != 0 {
		t.Errorf("exposures = %d/%d, want 0/0", resp.A.Exposures, resp.B.Exposures)
	}
	if resp.SufficientData || resp.Significant || resp.Note == "" {
		t.Errorf("empty results = %+v, want insufficient with a note", resp)
	}
	if resp.RelativeLift != nil {
		t.Errorf("relative_lift = %v, want null for zero baseline", *resp.RelativeLift)
	}
}

// End to end: seed exposures and conversions through the API and read
// the results back. With a 50/50 split over 2000 users, both variants
// land well past the small-sample guard.
func TestResultsEndToEnd(t *testing.T) {
	h := newTestServer(t)
	for i := 0; i < 2000; i++ {
		user := fmt.Sprintf("user-%d", i)
		body := fmt.Sprintf(`{"experiment":"onboarding","user":%q,"type":"exposure"}`, user)
		if rec := do(t, h, "POST", "/events", body); rec.Code != http.StatusCreated {
			t.Fatalf("exposure %d: status %d", i, rec.Code)
		}
		if i%10 == 0 {
			body := fmt.Sprintf(`{"experiment":"onboarding","user":%q,"type":"conversion"}`, user)
			if rec := do(t, h, "POST", "/events", body); rec.Code != http.StatusCreated {
				t.Fatalf("conversion %d: status %d", i, rec.Code)
			}
		}
	}

	rec := do(t, h, "GET", "/results?experiment=onboarding", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
	}
	var resp resultsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if total := resp.A.Exposures + resp.B.Exposures; total != 2000 {
		t.Errorf("total exposures = %d, want 2000", total)
	}
	if total := resp.A.Conversions + resp.B.Conversions; total != 200 {
		t.Errorf("total conversions = %d, want 200", total)
	}
	if !resp.SufficientData {
		t.Error("2000 users must be sufficient data")
	}
	if resp.OrphanConversions != 0 {
		t.Errorf("orphans = %d, want 0", resp.OrphanConversions)
	}
}

func TestHealthz(t *testing.T) {
	h := newTestServer(t)
	rec := do(t, h, "GET", "/healthz", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "ok" {
		t.Errorf("healthz = %d %q, want 200 ok", rec.Code, rec.Body)
	}
}

func TestNewRejectsBadAllocation(t *testing.T) {
	if _, err := New(store.NewMemoryStore(), 10001); err == nil {
		t.Error("allocation above 10000 basis points must fail at startup")
	}
	if _, err := New(store.NewMemoryStore(), -1); err == nil {
		t.Error("negative allocation must fail at startup")
	}
}
