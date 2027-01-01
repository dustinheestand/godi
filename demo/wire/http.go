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

// DryRunResponse is the JSON response body for POST /v1/dry-run.
type DryRunResponse struct {
	Decision domain.GateDecision `json:"decision"`
}

// PromoteResponse is the JSON response body for promotion endpoints.
type PromoteResponse struct {
	Decision domain.GateDecision      `json:"decision"`
	Receipt  *domain.PromotionReceipt `json:"receipt,omitempty"`
	Audit    *domain.PromotionAudit   `json:"audit,omitempty"`
}

// BatchCheckResponse is the JSON response body for POST /v1/deployments/batch-check.
type BatchCheckResponse struct {
	Result domain.BatchCheckResult `json:"result"`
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
