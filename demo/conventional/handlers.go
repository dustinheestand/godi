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

const (
	pathParamTicketID     = "ticket_id"
	headerWebhookDelivery = "X-Webhook-Delivery"
)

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

type webhookPayload struct {
	Ref        string `json:"ref"`
	HeadCommit *struct {
		ID string `json:"id"`
	} `json:"head_commit"`
	Artifacts []string `json:"artifacts"`
}

type batchCheckPayload struct {
	Author      string `json:"author"`
	Deployments []struct {
		Env       string   `json:"env"`
		Artifacts []string `json:"artifacts"`
	} `json:"deployments"`
}

// HTTPHandler returns the net/http router serving all four Release Gatekeeper
// endpoints wrapped with auth.HTTPMiddleware.
func (s *Service) HTTPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/dry-run", s.handleDryRun)
	mux.HandleFunc("POST /v1/releases/{ticket_id}/promote", s.handlePromote)
	mux.HandleFunc("POST /webhooks/git-tag", s.handleCommitPromote)
	mux.HandleFunc("POST /v1/deployments/batch-check", s.handleBatchCheck)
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

	eval, err := s.evaluateGate(r.Context(), evaluateInput{
		artifacts:     artifacts,
		resolveAuthor: func(context.Context) (domain.AuthorHandle, error) { return domain.AuthorHandle(author), nil },
		resolveEnv:    func(context.Context) (domain.Environment, error) { return env, nil },
	})
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, wire.DryRunResponse{Decision: eval.decision})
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

	eval, err := s.evaluateGate(r.Context(), evaluateInput{
		artifacts:     artifacts,
		resolveAuthor: func(context.Context) (domain.AuthorHandle, error) { return domain.AuthorHandle(author), nil },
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
	if !eval.decision.Allowed {
		wire.WriteJSON(w, http.StatusOK, wire.PromoteResponse{Decision: eval.decision})
		return
	}

	receipt, err := s.ledger.RecordPromotion(r.Context(), ledger.RecordInput{
		Env:         eval.decision.TargetEnv,
		ArtifactIDs: artifacts,
		PromotedBy:  eval.decision.Initiator,
		ApprovedBy:  eval.decision.RequestedBy,
		TicketID:    ticket,
		Now:         s.now(),
	})
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	audit := s.buildPromotionAudit(eval, receipt)
	wire.WriteJSON(w, http.StatusOK, wire.PromoteResponse{
		Decision: eval.decision,
		Receipt:  &receipt,
		Audit:    &audit,
	})
}

func (s *Service) handleCommitPromote(w http.ResponseWriter, r *http.Request) {
	raw, err := wire.ReadInboundRequest(r, s.maxBodyBytes)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	payload, err := wire.DecodeJSONPermissive[webhookPayload](raw.Body)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	if payload.HeadCommit == nil {
		writeHTTPError(w, fmt.Errorf("%w: missing required field head_commit", domain.ErrInvalidRequest))
		return
	}
	shaStr, err := requireField("head_commit.id", payload.HeadCommit.ID)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	sha := domain.CommitSHA(shaStr)

	env, err := parseWebhookTagEnv(payload.Ref)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	artifacts, err := parseArtifacts("artifacts", payload.Artifacts)
	if err != nil {
		writeHTTPError(w, err)
		return
	}

	eval, err := s.evaluateGate(r.Context(), evaluateInput{
		artifacts: artifacts,
		resolveAuthor: func(ctx context.Context) (domain.AuthorHandle, error) {
			rec, err := s.gitRepo.LookupCommit(ctx, sha)
			if err != nil {
				return "", err
			}
			return s.directory.LookupAuthorByEmail(ctx, rec.AuthorEmail)
		},
		resolveEnv: func(context.Context) (domain.Environment, error) { return env, nil },
	})
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	if !eval.decision.Allowed {
		wire.WriteJSON(w, http.StatusOK, wire.PromoteResponse{Decision: eval.decision})
		return
	}

	ticketStr, err := requireField(headerWebhookDelivery+" header", raw.Headers.Get(headerWebhookDelivery))
	if err != nil {
		writeHTTPError(w, err)
		return
	}

	receipt, err := s.ledger.RecordPromotion(r.Context(), ledger.RecordInput{
		Env:         eval.decision.TargetEnv,
		ArtifactIDs: artifacts,
		PromotedBy:  eval.decision.Initiator,
		ApprovedBy:  eval.decision.RequestedBy,
		TicketID:    domain.TicketID(ticketStr),
		Now:         s.now(),
	})
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	audit := s.buildPromotionAudit(eval, receipt)
	wire.WriteJSON(w, http.StatusOK, wire.PromoteResponse{
		Decision: eval.decision,
		Receipt:  &receipt,
		Audit:    &audit,
	})
}

func (s *Service) handleBatchCheck(w http.ResponseWriter, r *http.Request) {
	raw, err := wire.ReadInboundRequest(r, s.maxBodyBytes)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	payload, err := wire.DecodeJSONStrict[batchCheckPayload](raw.Body)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	author, err := requireField("author", payload.Author)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	if len(payload.Deployments) == 0 {
		writeHTTPError(w, fmt.Errorf("%w: deployments must contain at least one target", domain.ErrInvalidRequest))
		return
	}
	targets := make([]batchDeploymentInput, len(payload.Deployments))
	for i, dep := range payload.Deployments {
		env, err := domain.ParseEnvironment(dep.Env)
		if err != nil {
			writeHTTPError(w, fmt.Errorf("deployments[%d].env: %w", i, err))
			return
		}
		artifacts, err := parseArtifacts(fmt.Sprintf("deployments[%d].artifacts", i), dep.Artifacts)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		targets[i] = batchDeploymentInput{env: env, artifacts: artifacts}
	}

	result, err := s.evaluateBatchCheck(r.Context(), domain.AuthorHandle(author), targets)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	wire.WriteJSON(w, http.StatusOK, wire.BatchCheckResponse{Result: result})
}

func parseWebhookTagEnv(rawRef string) (domain.Environment, error) {
	ref := strings.TrimSpace(rawRef)
	rest, ok := strings.CutPrefix(ref, "refs/tags/")
	if !ok {
		return "", fmt.Errorf("%w: webhook ref %q must start with refs/tags/", domain.ErrInvalidRequest, rawRef)
	}
	envRaw, tag, ok := strings.Cut(rest, "/")
	if !ok || strings.TrimSpace(tag) == "" {
		return "", fmt.Errorf("%w: webhook ref %q must match refs/tags/<env>/<tag>", domain.ErrInvalidRequest, rawRef)
	}
	return domain.ParseEnvironment(envRaw)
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
