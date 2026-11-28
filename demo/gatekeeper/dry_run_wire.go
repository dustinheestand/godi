package gatekeeper

import (
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
)

func dryRunWireModule() fx.Option {
	return fx.Options(
		fxscope.From(decodeDryRunPayload, scope.WithName("dryRunPayload")),
		fxscope.Case[AuthorScope](fxscope.Map[DryRunScope](parseDryRunAuthor, scope.WithName("dryRunAuthor"))),
		fxscope.Case[GateScope](fxscope.Map[DryRunScope](parseDryRunEnv, scope.WithName("dryRunEnv"))),
		fxscope.Case[GateScope](fxscope.Map[DryRunScope](parseDryRunArtifacts, scope.WithName("dryRunArtifacts"))),
	)
}

// dryRunPayload is the raw JSON wire schema for POST /v1/dry-run.
// It is unexported and confined strictly to DryRunScope's wire parsers.
type dryRunPayload struct {
	Change      *dryRunChangePayload `json:"change"`
	TargetTrack string               `json:"target_track"`
}

type dryRunChangePayload struct {
	Author    string   `json:"author"`
	Artifacts []string `json:"artifacts"`
}

func decodeDryRunPayload(s DryRunScope) (dryRunPayload, error) {
	return wire.DecodeJSONStrict[dryRunPayload](s.Req.Body)
}

func parseDryRunAuthor(p dryRunPayload) (domain.AuthorHandle, error) {
	if p.Change == nil {
		return "", fmt.Errorf("%w: missing required field change", domain.ErrInvalidRequest)
	}
	author, err := requireField("change.author", p.Change.Author)
	if err != nil {
		return "", err
	}
	return domain.AuthorHandle(author), nil
}

func parseDryRunEnv(p dryRunPayload) (domain.Environment, error) {
	return domain.ParseEnvironment(p.TargetTrack)
}

func parseDryRunArtifacts(p dryRunPayload) ([]domain.ArtifactID, error) {
	if p.Change == nil {
		return nil, fmt.Errorf("%w: missing required field change", domain.ErrInvalidRequest)
	}
	return parseArtifacts("change.artifacts", p.Change.Artifacts)
}
