package conventional

import (
	"fmt"
	"strings"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

const (
	pathParamTicketID     = "ticket_id"
	headerWebhookDelivery = "X-Webhook-Delivery"
)

// DryRunRequest represents a validated policy evaluation request.
type DryRunRequest struct {
	Author    domain.AuthorHandle
	Artifacts []domain.ArtifactID
	Env       domain.Environment
}

// PromoteRequest represents a validated ticket-based release promotion request.
// ExplicitEnv is empty when the target environment should be resolved via ticket routing.
type PromoteRequest struct {
	Author      domain.AuthorHandle
	Artifacts   []domain.ArtifactID
	TicketID    domain.TicketID
	ExplicitEnv domain.Environment
}

// CommitPromoteRequest represents a validated git-tag webhook promotion request.
// DeliveryID holds the raw X-Webhook-Delivery header and is validated only if
// the gate decision allows promotion.
type CommitPromoteRequest struct {
	CommitSHA  domain.CommitSHA
	Artifacts  []domain.ArtifactID
	Env        domain.Environment
	DeliveryID string
}

// DeploymentTarget pairs a target environment with the artifacts to evaluate for it.
type DeploymentTarget struct {
	Env       domain.Environment
	Artifacts []domain.ArtifactID
}

// BatchCheckRequest represents a validated multi-environment batch check request.
type BatchCheckRequest struct {
	Author      domain.AuthorHandle
	Deployments []DeploymentTarget
}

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

// ParseDryRunRequest strictly decodes and validates a POST /v1/dry-run request.
func ParseDryRunRequest(raw wire.InboundRequest) (DryRunRequest, error) {
	payload, err := wire.DecodeJSONStrict[dryRunPayload](raw.Body)
	if err != nil {
		return DryRunRequest{}, err
	}
	if payload.Change == nil {
		return DryRunRequest{}, fmt.Errorf("%w: missing required field change", domain.ErrInvalidRequest)
	}
	author, err := requireField("change.author", payload.Change.Author)
	if err != nil {
		return DryRunRequest{}, err
	}
	artifacts, err := parseArtifacts("change.artifacts", payload.Change.Artifacts)
	if err != nil {
		return DryRunRequest{}, err
	}
	env, err := domain.ParseEnvironment(payload.TargetTrack)
	if err != nil {
		return DryRunRequest{}, err
	}
	return DryRunRequest{
		Author:    domain.AuthorHandle(author),
		Artifacts: artifacts,
		Env:       env,
	}, nil
}

// ParsePromoteRequest strictly decodes and validates a POST /v1/releases/{ticket_id}/promote request.
func ParsePromoteRequest(raw wire.InboundRequest) (PromoteRequest, error) {
	payload, err := wire.DecodeJSONStrict[promotePayload](raw.Body)
	if err != nil {
		return PromoteRequest{}, err
	}
	if payload.Release == nil || payload.Release.Bundle == nil {
		return PromoteRequest{}, fmt.Errorf("%w: missing required field release.bundle", domain.ErrInvalidRequest)
	}
	author, err := requireField("release.initiator", payload.Release.Initiator)
	if err != nil {
		return PromoteRequest{}, err
	}
	artifacts, err := parseArtifacts("release.bundle.refs", payload.Release.Bundle.Refs)
	if err != nil {
		return PromoteRequest{}, err
	}
	ticketStr, err := requireField(pathParamTicketID+" path parameter", raw.Path[pathParamTicketID])
	if err != nil {
		return PromoteRequest{}, err
	}

	var explicitEnv domain.Environment
	if payload.Destination != nil && strings.TrimSpace(payload.Destination.Env) != "" {
		explicitEnv, err = domain.ParseEnvironment(payload.Destination.Env)
		if err != nil {
			return PromoteRequest{}, err
		}
	}

	return PromoteRequest{
		Author:      domain.AuthorHandle(author),
		Artifacts:   artifacts,
		TicketID:    domain.TicketID(ticketStr),
		ExplicitEnv: explicitEnv,
	}, nil
}

// ParseCommitPromoteRequest permissively decodes and validates a POST /webhooks/git-tag request.
func ParseCommitPromoteRequest(raw wire.InboundRequest) (CommitPromoteRequest, error) {
	payload, err := wire.DecodeJSONPermissive[webhookPayload](raw.Body)
	if err != nil {
		return CommitPromoteRequest{}, err
	}
	if payload.HeadCommit == nil {
		return CommitPromoteRequest{}, fmt.Errorf("%w: missing required field head_commit", domain.ErrInvalidRequest)
	}
	shaStr, err := requireField("head_commit.id", payload.HeadCommit.ID)
	if err != nil {
		return CommitPromoteRequest{}, err
	}
	env, err := parseWebhookTagEnv(payload.Ref)
	if err != nil {
		return CommitPromoteRequest{}, err
	}
	artifacts, err := parseArtifacts("artifacts", payload.Artifacts)
	if err != nil {
		return CommitPromoteRequest{}, err
	}
	return CommitPromoteRequest{
		CommitSHA:  domain.CommitSHA(shaStr),
		Artifacts:  artifacts,
		Env:        env,
		DeliveryID: raw.Headers.Get(headerWebhookDelivery),
	}, nil
}

// ParseWebhookDeliveryID validates the X-Webhook-Delivery identifier into a TicketID.
func ParseWebhookDeliveryID(raw string) (domain.TicketID, error) {
	id, err := requireField(headerWebhookDelivery+" header", raw)
	if err != nil {
		return "", err
	}
	return domain.TicketID(id), nil
}

// ParseBatchCheckRequest strictly decodes and validates a POST /v1/deployments/batch-check request.
func ParseBatchCheckRequest(raw wire.InboundRequest) (BatchCheckRequest, error) {
	payload, err := wire.DecodeJSONStrict[batchCheckPayload](raw.Body)
	if err != nil {
		return BatchCheckRequest{}, err
	}
	author, err := requireField("author", payload.Author)
	if err != nil {
		return BatchCheckRequest{}, err
	}
	if len(payload.Deployments) == 0 {
		return BatchCheckRequest{}, fmt.Errorf("%w: deployments must contain at least one target", domain.ErrInvalidRequest)
	}
	targets := make([]DeploymentTarget, len(payload.Deployments))
	for i, dep := range payload.Deployments {
		env, err := domain.ParseEnvironment(dep.Env)
		if err != nil {
			return BatchCheckRequest{}, fmt.Errorf("deployments[%d].env: %w", i, err)
		}
		artifacts, err := parseArtifacts(fmt.Sprintf("deployments[%d].artifacts", i), dep.Artifacts)
		if err != nil {
			return BatchCheckRequest{}, err
		}
		targets[i] = DeploymentTarget{Env: env, Artifacts: artifacts}
	}
	return BatchCheckRequest{
		Author:      domain.AuthorHandle(author),
		Deployments: targets,
	}, nil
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
