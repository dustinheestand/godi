package conventional

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

const pathParamTicketID = "ticket_id"

type dryRunPayload struct {
	Change *struct {
		Author    string   `json:"author"`
		Artifacts []string `json:"artifacts"`
	} `json:"change"`
	TargetTrack string `json:"target_track"`
}

type promotePayload struct {
	Release *struct {
		Initiator string `json:"initiator"`
		Bundle    *struct {
			Refs []string `json:"refs"`
		} `json:"bundle"`
	} `json:"release"`
	Destination *struct {
		Env string `json:"env"`
	} `json:"destination"`
}

// HTTPHandler returns the net/http router serving the Release Gatekeeper
// endpoints wrapped with auth.HTTPMiddleware.
func (s *Service) HTTPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/dry-run", s.handleDryRun)
	mux.HandleFunc("POST /v1/releases/{ticket_id}/promote", s.handlePromote)
	return auth.HTTPMiddleware(mux)
}

func (s *Service) handleDryRun(w http.ResponseWriter, r *http.Request) {
	raw, err := wire.ReadInboundRequest(r, s.maxBodyBytes)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	payload, err := wire.DecodeJSONStrict[dryRunPayload](raw.Body)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	if payload.Change == nil {
		writeHTTPError(w, fmt.Errorf("%w: missing required field change", domain.ErrInvalidRequest))
		return
	}
	author, err := requireField("change.author", payload.Change.Author)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	artifacts, err := parseArtifacts("change.artifacts", payload.Change.Artifacts)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	env, err := domain.ParseEnvironment(payload.TargetTrack)
	if err != nil {
		writeHTTPError(w, err)
		return
	}

	decision, err := s.evaluateGate(r.Context(), evaluateInput{
		artifacts:  artifacts,
		author:     domain.AuthorHandle(author),
		resolveEnv: func(context.Context) (domain.Environment, error) { return env, nil },
	})
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, wire.DryRunResponse{Decision: decision})
}

func (s *Service) handlePromote(w http.ResponseWriter, r *http.Request) {
	raw, err := wire.ReadInboundRequest(r, s.maxBodyBytes, pathParamTicketID)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	payload, err := wire.DecodeJSONStrict[promotePayload](raw.Body)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	if payload.Release == nil || payload.Release.Bundle == nil {
		writeHTTPError(w, fmt.Errorf("%w: missing required field release.bundle", domain.ErrInvalidRequest))
		return
	}
	author, err := requireField("release.initiator", payload.Release.Initiator)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	artifacts, err := parseArtifacts("release.bundle.refs", payload.Release.Bundle.Refs)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	ticketStr, err := requireField(pathParamTicketID+" path parameter", raw.Path[pathParamTicketID])
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	ticket := domain.TicketID(ticketStr)

	var explicitEnv domain.Environment
	if payload.Destination != nil && strings.TrimSpace(payload.Destination.Env) != "" {
		explicitEnv, err = domain.ParseEnvironment(payload.Destination.Env)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
	}

	decision, err := s.evaluateGate(r.Context(), evaluateInput{
		artifacts: artifacts,
		author:    domain.AuthorHandle(author),
		resolveEnv: func(ctx context.Context) (domain.Environment, error) {
			if explicitEnv != "" {
				return explicitEnv, nil
			}
			return s.directory.LookupTicketEnv(ctx, ticket)
		},
	})
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	if !decision.Allowed {
		wire.WriteJSON(w, http.StatusOK, wire.PromoteResponse{Decision: decision})
		return
	}

	receipt, err := s.ledger.RecordPromotion(r.Context(), ledger.RecordInput{
		Env:         decision.TargetEnv,
		ArtifactIDs: artifacts,
		PromotedBy:  decision.Initiator,
		ApprovedBy:  decision.RequestedBy,
		TicketID:    ticket,
		Now:         s.now(),
	})
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, wire.PromoteResponse{Decision: decision, Receipt: &receipt})
}

func requireField(field, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: missing required field %s", domain.ErrInvalidRequest, field)
	}
	return trimmed, nil
}

func parseArtifacts(field string, raw []string) ([]domain.ArtifactID, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: %s must contain at least one artifact", domain.ErrInvalidRequest, field)
	}
	out := make([]domain.ArtifactID, len(raw))
	for i, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: %s[%d] must be non-empty", domain.ErrInvalidRequest, field, i)
		}
		out[i] = domain.ArtifactID(trimmed)
	}
	return out, nil
}

func writeHTTPError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, wire.ErrBodyTooLarge):
		status = http.StatusRequestEntityTooLarge
	case errors.Is(err, domain.ErrInvalidRequest):
		status = http.StatusBadRequest
	case errors.Is(err, auth.ErrUnauthenticated):
		status = http.StatusUnauthorized
	case errors.Is(err, domain.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, ledger.ErrAlreadyPromoted):
		status = http.StatusConflict
	}
	wire.WriteJSON(w, status, wire.ErrorResponse{Error: err.Error()})
}
