// Package wire defines HTTP/JSON transport primitives for the Release Gatekeeper
// service: immutable raw inbound request snapshots, strict/permissive JSON
// decoders, and JSON response DTOs.
//
// Inbound wire data is intentionally left unparsed and unvalidated inside
// InboundRequest so concrete scope tokens stay immutable while all decoding,
// validation, and derivation happen lazily inside memoized boundary Sources.
package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/dustinheestand/godi/demo/domain"
)

// DefaultMaxBodyBytes caps inbound HTTP request bodies at 1 MiB.
const DefaultMaxBodyBytes int64 = 1 << 20

// ErrBodyTooLarge is returned when an inbound HTTP body exceeds the allowed limit.
var ErrBodyTooLarge = errors.New("wire: request body exceeds maximum allowed size")

// InboundRequest is an immutable snapshot of an inbound HTTP request's raw wire
// inputs: unparsed body bytes, extracted route path parameters, and cloned
// HTTP headers.
type InboundRequest struct {
	Body    []byte
	Path    map[string]string
	Headers http.Header
}

// ReadInboundRequest snapshots an *http.Request's raw wire inputs without
// parsing or validating them. Only the requested pathKeys are extracted from
// r.PathValue so scopes remain minimal and predictable.
func ReadInboundRequest(r *http.Request, maxBodyBytes int64, pathKeys ...string) (InboundRequest, error) {
	var body []byte
	if r.Body != nil {
		limited := io.LimitReader(r.Body, maxBodyBytes+1)
		raw, err := io.ReadAll(limited)
		if err != nil {
			return InboundRequest{}, fmt.Errorf("wire: reading request body: %w", err)
		}
		if int64(len(raw)) > maxBodyBytes {
			return InboundRequest{}, ErrBodyTooLarge
		}
		body = raw
	}

	var path map[string]string
	if len(pathKeys) > 0 {
		path = make(map[string]string, len(pathKeys))
		for _, key := range pathKeys {
			path[key] = r.PathValue(key)
		}
	}

	return InboundRequest{
		Body:    body,
		Path:    path,
		Headers: r.Header.Clone(),
	}, nil
}

// DecodeJSONStrict decodes a single JSON value from body, rejecting empty
// bodies, unknown fields, malformed syntax, and trailing tokens.
// Any failure wraps domain.ErrInvalidRequest.
func DecodeJSONStrict[T any](body []byte) (T, error) {
	return decodeJSON[T](body, true)
}

// DecodeJSONPermissive decodes a single JSON value from body while ignoring
// unknown fields (appropriate for third-party webhook payloads whose schema
// the service does not control). Empty bodies, malformed syntax, and trailing
// tokens still fail with domain.ErrInvalidRequest.
func DecodeJSONPermissive[T any](body []byte) (T, error) {
	return decodeJSON[T](body, false)
}

func decodeJSON[T any](body []byte, disallowUnknown bool) (T, error) {
	var zero T
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return zero, fmt.Errorf("%w: empty JSON body", domain.ErrInvalidRequest)
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if disallowUnknown {
		dec.DisallowUnknownFields()
	}

	var out T
	if err := dec.Decode(&out); err != nil {
		return zero, fmt.Errorf("%w: malformed JSON: %v", domain.ErrInvalidRequest, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return zero, fmt.Errorf("%w: unexpected trailing JSON data", domain.ErrInvalidRequest)
	}
	return out, nil
}

// ErrorResponse is the JSON envelope returned on HTTP 4xx/5xx responses.
type ErrorResponse struct {
	Error string `json:"error"`
}

// CallerJSON is the wire JSON representation of domain.Caller.
type CallerJSON struct {
	Subject string `json:"subject"`
	Team    string `json:"team"`
	IsBot   bool   `json:"is_bot,omitempty"`
}

// PolicyVerdictJSON is the wire JSON representation of domain.PolicyVerdict.
type PolicyVerdictJSON struct {
	Policy string `json:"policy"`
	Passed bool   `json:"passed"`
	Reason string `json:"reason"`
}

// ArtifactAssessmentJSON is the wire JSON representation of domain.ArtifactAssessment.
type ArtifactAssessmentJSON struct {
	ArtifactID string              `json:"artifact_id"`
	Digest     string              `json:"digest"`
	Verdicts   []PolicyVerdictJSON `json:"verdicts"`
	Allowed    bool                `json:"allowed"`
}

// GateDecisionJSON is the wire JSON representation of domain.GateDecision.
type GateDecisionJSON struct {
	Allowed         bool                     `json:"allowed"`
	TargetEnv       string                   `json:"target_env"`
	Initiator       string                   `json:"initiator"`
	InitiatorTrust  string                   `json:"initiator_trust"`
	RequestedBy     CallerJSON               `json:"requested_by"`
	GateVerdicts    []PolicyVerdictJSON      `json:"gate_verdicts,omitempty"`
	Assessments     []ArtifactAssessmentJSON `json:"assessments"`
	BlockingReasons []string                 `json:"blocking_reasons,omitempty"`
}

// PromotionReceiptJSON is the wire JSON representation of domain.PromotionReceipt.
type PromotionReceiptJSON struct {
	PromotionID   string     `json:"promotion_id"`
	Env           string     `json:"env"`
	ArtifactIDs   []string   `json:"artifact_ids"`
	PromotedBy    string     `json:"promoted_by"`
	ApprovedBy    CallerJSON `json:"approved_by"`
	TicketID      string     `json:"ticket_id"`
	RecordedAt    time.Time  `json:"recorded_at"`
	LedgerVersion int64      `json:"ledger_version"`
}

// DryRunResponse is the JSON response body for POST /v1/dry-run.
type DryRunResponse struct {
	Decision GateDecisionJSON `json:"decision"`
}

// PromoteResponse is the JSON response body for promotion endpoints.
type PromoteResponse struct {
	Decision GateDecisionJSON      `json:"decision"`
	Receipt  *PromotionReceiptJSON `json:"receipt,omitempty"`
}

// NewDryRunResponse converts a domain.GateDecision into its JSON response body.
func NewDryRunResponse(decision domain.GateDecision) DryRunResponse {
	return DryRunResponse{Decision: toGateDecisionJSON(decision)}
}

// NewPromoteResponse converts a domain decision and optional receipt into a JSON response body.
func NewPromoteResponse(decision domain.GateDecision, receipt *domain.PromotionReceipt) PromoteResponse {
	resp := PromoteResponse{Decision: toGateDecisionJSON(decision)}
	if receipt != nil {
		r := toPromotionReceiptJSON(*receipt)
		resp.Receipt = &r
	}
	return resp
}

func toGateDecisionJSON(d domain.GateDecision) GateDecisionJSON {
	var gateVerdicts []PolicyVerdictJSON
	if len(d.GateVerdicts) > 0 {
		gateVerdicts = make([]PolicyVerdictJSON, len(d.GateVerdicts))
		for i, v := range d.GateVerdicts {
			gateVerdicts[i] = PolicyVerdictJSON{
				Policy: v.Policy,
				Passed: v.Passed,
				Reason: v.Reason,
			}
		}
	}
	assessments := make([]ArtifactAssessmentJSON, len(d.Assessments))
	for i, a := range d.Assessments {
		verdicts := make([]PolicyVerdictJSON, len(a.Verdicts))
		for j, v := range a.Verdicts {
			verdicts[j] = PolicyVerdictJSON{
				Policy: v.Policy,
				Passed: v.Passed,
				Reason: v.Reason,
			}
		}
		assessments[i] = ArtifactAssessmentJSON{
			ArtifactID: string(a.ArtifactID),
			Digest:     a.Digest,
			Verdicts:   verdicts,
			Allowed:    a.Allowed,
		}
	}
	return GateDecisionJSON{
		Allowed:        d.Allowed,
		TargetEnv:      string(d.TargetEnv),
		Initiator:      string(d.Initiator),
		InitiatorTrust: d.InitiatorTrust.String(),
		RequestedBy: CallerJSON{
			Subject: d.RequestedBy.Subject,
			Team:    d.RequestedBy.Team,
			IsBot:   d.RequestedBy.IsBot,
		},
		GateVerdicts:    gateVerdicts,
		Assessments:     assessments,
		BlockingReasons: d.BlockingReasons,
	}
}

func toPromotionReceiptJSON(r domain.PromotionReceipt) PromotionReceiptJSON {
	ids := make([]string, len(r.ArtifactIDs))
	for i, id := range r.ArtifactIDs {
		ids[i] = string(id)
	}
	return PromotionReceiptJSON{
		PromotionID: r.PromotionID,
		Env:         string(r.Env),
		ArtifactIDs: ids,
		PromotedBy:  string(r.PromotedBy),
		ApprovedBy: CallerJSON{
			Subject: r.ApprovedBy.Subject,
			Team:    r.ApprovedBy.Team,
			IsBot:   r.ApprovedBy.IsBot,
		},
		TicketID:      string(r.TicketID),
		RecordedAt:    r.RecordedAt,
		LedgerVersion: r.LedgerVersion,
	}
}

// WriteJSON encodes v as JSON and writes it with the given HTTP status code.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal encoding error"}` + "\n"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(data, '\n'))
}
