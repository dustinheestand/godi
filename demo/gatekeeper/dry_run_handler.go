package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type dryRunFunc func(ctx context.Context, req wire.InboundRequest) (wire.DryRunResponse, error)

type dryRunHandlerModule struct {
	fx.In
	Decision source.Source[GateScope, domain.GateDecision]
}

func provideDryRunHandler() fx.Option {
	return fx.Options(
		fxscope.RegisterScope[DryRunScope](),
		fx.Provide(func(m dryRunHandlerModule) dryRunFunc { return m.handle }),
	)
}

func (m dryRunHandlerModule) handle(ctx context.Context, req wire.InboundRequest) (wire.DryRunResponse, error) {
	s := DryRunScope{Req: req}
	ctx = scope.Enter(ctx, s)

	decision, err := m.Decision(ctx, s)
	if err != nil {
		return wire.DryRunResponse{}, fmt.Errorf("dry-run evaluate: %w", err)
	}
	return wire.DryRunResponse{Decision: decision}, nil
}
