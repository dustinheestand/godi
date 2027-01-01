package conventional

import (
	"context"
	"errors"
	"net/http"

	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

// gatekeeperService is the narrow use-case interface consumed by the HTTP
// transport layer so HTTP routing, decoding, and status mapping can be tested
// independently from the service's collaborators.
type gatekeeperService interface {
	DryRun(ctx context.Context, req DryRunRequest) (domain.GateDecision, error)
	Promote(ctx context.Context, req PromoteRequest) (PromoteResult, error)
	CommitPromote(ctx context.Context, req CommitPromoteRequest) (PromoteResult, error)
	BatchCheck(ctx context.Context, req BatchCheckRequest) (domain.BatchCheckResult, error)
}

// HTTPHandler returns the net/http router serving all four Release Gatekeeper
// endpoints wrapped with auth.HTTPMiddleware.
func (s *Service) HTTPHandler() http.Handler {
	return newHTTPHandler(s, s.maxBodyBytes)
}

type httpTransport struct {
	svc          gatekeeperService
	maxBodyBytes int64
}

func newHTTPHandler(svc gatekeeperService, maxBodyBytes int64) http.Handler {
	t := &httpTransport{svc: svc, maxBodyBytes: maxBodyBytes}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/dry-run", t.handleDryRun)
	mux.HandleFunc("POST /v1/releases/{ticket_id}/promote", t.handlePromote)
	mux.HandleFunc("POST /webhooks/git-tag", t.handleCommitPromote)
	mux.HandleFunc("POST /v1/deployments/batch-check", t.handleBatchCheck)
	return auth.HTTPMiddleware(mux)
}

func (h *httpTransport) handleDryRun(w http.ResponseWriter, r *http.Request) {
	raw, err := wire.ReadInboundRequest(r, h.maxBodyBytes)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	req, err := ParseDryRunRequest(raw)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	decision, err := h.svc.DryRun(r.Context(), req)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, wire.DryRunResponse{Decision: decision})
}

func (h *httpTransport) handlePromote(w http.ResponseWriter, r *http.Request) {
	raw, err := wire.ReadInboundRequest(r, h.maxBodyBytes, pathParamTicketID)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	req, err := ParsePromoteRequest(raw)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	res, err := h.svc.Promote(r.Context(), req)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, wire.PromoteResponse{
		Decision: res.Decision,
		Receipt:  res.Receipt,
		Audit:    res.Audit,
	})
}

func (h *httpTransport) handleCommitPromote(w http.ResponseWriter, r *http.Request) {
	raw, err := wire.ReadInboundRequest(r, h.maxBodyBytes)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	req, err := ParseCommitPromoteRequest(raw)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	res, err := h.svc.CommitPromote(r.Context(), req)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, wire.PromoteResponse{
		Decision: res.Decision,
		Receipt:  res.Receipt,
		Audit:    res.Audit,
	})
}

func (h *httpTransport) handleBatchCheck(w http.ResponseWriter, r *http.Request) {
	raw, err := wire.ReadInboundRequest(r, h.maxBodyBytes)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	req, err := ParseBatchCheckRequest(raw)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	result, err := h.svc.BatchCheck(r.Context(), req)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, wire.BatchCheckResponse{Result: result})
}

func httpStatusForError(err error) int {
	switch {
	case errors.Is(err, wire.ErrBodyTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, domain.ErrInvalidRequest):
		return http.StatusBadRequest
	case errors.Is(err, auth.ErrUnauthenticated):
		return http.StatusUnauthorized
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, ledger.ErrAlreadyPromoted):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

func writeHTTPError(w http.ResponseWriter, err error) {
	wire.WriteJSON(w, httpStatusForError(err), wire.ErrorResponse{Error: err.Error()})
}
