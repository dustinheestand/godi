package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

// DryRunHandler serves DryRunEvaluate using the single shared GateScope graph.
type DryRunHandler struct {
	decision source.Source[GateScope, domain.GateDecision]
}

type dryRunHandlerIn struct {
	fx.In
	Decision source.Source[GateScope, domain.GateDecision]
}

func provideDryRunHandler() fx.Option {
	return fx.Provide(newDryRunHandler)
}

func newDryRunHandler(in dryRunHandlerIn) *DryRunHandler {
	return &DryRunHandler{decision: in.Decision}
}

func (h *DryRunHandler) Handle(ctx context.Context, req domain.DryRunRequest) (domain.DryRunResponse, error) {
	s := DryRunScope{Req: req}
	ctx = scope.Enter(ctx, s)

	decision, err := h.decision(ctx, s)
	if err != nil {
		return domain.DryRunResponse{}, fmt.Errorf("dry-run evaluate: %w", err)
	}
	return domain.DryRunResponse{Decision: decision}, nil
}
