package wire

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/domain"
)

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
func (e errReader) Close() error             { return nil }

func TestReadInboundRequest_snapshotsBodyPathAndHeaders(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/releases/REL-1/promote", strings.NewReader(`{"ok":true}`))
	r.SetPathValue("ticket_id", "REL-1")
	r.Header.Set("X-Webhook-Delivery", "deliv-1")

	got, err := ReadInboundRequest(r, DefaultMaxBodyBytes, "ticket_id")
	if err != nil {
		t.Fatalf("ReadInboundRequest: %v", err)
	}

	// Mutating original headers after snapshot must not affect InboundRequest.
	r.Header.Set("X-Webhook-Delivery", "mutated")

	want := InboundRequest{
		Body:    []byte(`{"ok":true}`),
		Path:    map[string]string{"ticket_id": "REL-1"},
		Headers: http.Header{"X-Webhook-Delivery": []string{"deliv-1"}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("InboundRequest mismatch (-want +got):\n%s", diff)
	}
}

func TestReadInboundRequest_nilBodyAndNoPathKeys(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/dry-run", nil)
	r.Body = nil

	got, err := ReadInboundRequest(r, DefaultMaxBodyBytes)
	if err != nil {
		t.Fatalf("ReadInboundRequest: %v", err)
	}
	want := InboundRequest{Headers: http.Header{}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("InboundRequest mismatch (-want +got):\n%s", diff)
	}
}

func TestReadInboundRequest_rejectsBodyTooLarge(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/dry-run", strings.NewReader("0123456789"))

	if _, err := ReadInboundRequest(r, 4); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("got err %v, want ErrBodyTooLarge", err)
	}
}

func TestReadInboundRequest_propagatesBodyReadError(t *testing.T) {
	boom := errors.New("connection reset")
	r := httptest.NewRequest(http.MethodPost, "/v1/dry-run", nil)
	r.Body = errReader{err: boom}

	if _, err := ReadInboundRequest(r, DefaultMaxBodyBytes); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
}

type samplePayload struct {
	Name string `json:"name"`
}

func TestDecodeJSONStrict_decodesValidObject(t *testing.T) {
	got, err := DecodeJSONStrict[samplePayload]([]byte(`{"name":"alice"}`))
	if err != nil {
		t.Fatalf("DecodeJSONStrict: %v", err)
	}
	if diff := cmp.Diff(samplePayload{Name: "alice"}, got); diff != "" {
		t.Fatalf("payload mismatch (-want +got):\n%s", diff)
	}
}

func TestDecodeJSONStrict_rejectsBadInputs(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{name: "empty", body: ""},
		{name: "whitespace", body: "   \n\t "},
		{name: "malformed syntax", body: `{"name":`},
		{name: "unknown field", body: `{"name":"alice","extra":1}`},
		{name: "wrong type", body: `{"name":123}`},
		{name: "trailing JSON", body: `{"name":"alice"}{"name":"bob"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeJSONStrict[samplePayload]([]byte(tc.body)); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}
}

func TestDecodeJSONPermissive_ignoresUnknownFields(t *testing.T) {
	got, err := DecodeJSONPermissive[samplePayload]([]byte(`{"name":"alice","repository":"acme/payments"}`))
	if err != nil {
		t.Fatalf("DecodeJSONPermissive: %v", err)
	}
	if diff := cmp.Diff(samplePayload{Name: "alice"}, got); diff != "" {
		t.Fatalf("payload mismatch (-want +got):\n%s", diff)
	}
}

func TestResponseConstructors_convertDomainTypes(t *testing.T) {
	ts := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	caller := domain.Caller{Subject: "releng-bot", Team: "release", IsBot: true}
	decision := domain.GateDecision{
		Allowed:        true,
		TargetEnv:      domain.EnvProd,
		Initiator:      "alice",
		InitiatorTrust: domain.TrustMaintainer,
		RequestedBy:    caller,
		GateVerdicts:   []domain.PolicyVerdict{{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"}},
		Assessments: []domain.ArtifactAssessment{
			{
				ArtifactID: "api@v1",
				Digest:     "sha256:aaa",
				Verdicts:   []domain.PolicyVerdict{{Policy: "signature", Passed: true, Reason: "signed"}},
				Allowed:    true,
			},
		},
		BlockingReasons: []string{"none"},
	}
	receipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   []domain.ArtifactID{"api@v1"},
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "REL-1",
		RecordedAt:    ts,
		LedgerVersion: 1,
	}

	wantDecision := GateDecisionJSON{
		Allowed:        true,
		TargetEnv:      "prod",
		Initiator:      "alice",
		InitiatorTrust: "maintainer",
		RequestedBy:    CallerJSON{Subject: "releng-bot", Team: "release", IsBot: true},
		GateVerdicts:   []PolicyVerdictJSON{{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"}},
		Assessments: []ArtifactAssessmentJSON{
			{
				ArtifactID: "api@v1",
				Digest:     "sha256:aaa",
				Verdicts:   []PolicyVerdictJSON{{Policy: "signature", Passed: true, Reason: "signed"}},
				Allowed:    true,
			},
		},
		BlockingReasons: []string{"none"},
	}

	gotDry := NewDryRunResponse(decision)
	if diff := cmp.Diff(DryRunResponse{Decision: wantDecision}, gotDry); diff != "" {
		t.Fatalf("DryRunResponse mismatch (-want +got):\n%s", diff)
	}

	gotProm := NewPromoteResponse(decision, &receipt)
	wantProm := PromoteResponse{
		Decision: wantDecision,
		Receipt: &PromotionReceiptJSON{
			PromotionID:   "promo-0001",
			Env:           "prod",
			ArtifactIDs:   []string{"api@v1"},
			PromotedBy:    "alice",
			ApprovedBy:    CallerJSON{Subject: "releng-bot", Team: "release", IsBot: true},
			TicketID:      "REL-1",
			RecordedAt:    ts,
			LedgerVersion: 1,
		},
	}
	if diff := cmp.Diff(wantProm, gotProm); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}

	gotBlocked := NewPromoteResponse(decision, nil)
	if diff := cmp.Diff(PromoteResponse{Decision: wantDecision}, gotBlocked); diff != "" {
		t.Fatalf("blocked PromoteResponse mismatch (-want +got):\n%s", diff)
	}
}

func TestWriteJSON_encodesBodyAndHandlesMarshalError(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, http.StatusCreated, ErrorResponse{Error: "created"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	if got := rec.Body.String(); got != "{\"error\":\"created\"}\n" {
		t.Fatalf("body = %q", got)
	}

	errRec := httptest.NewRecorder()
	WriteJSON(errRec, http.StatusOK, make(chan int))
	if errRec.Code != http.StatusInternalServerError {
		t.Fatalf("marshal error status = %d, want 500", errRec.Code)
	}
}
