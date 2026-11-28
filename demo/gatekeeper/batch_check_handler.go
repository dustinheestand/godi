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

type batchCheckFunc func(ctx context.Context, req wire.InboundRequest) (wire.BatchCheckResponse, error)

type batchCheckHandlerModule struct {
	fx.In
	Result source.Source[BatchCheckScope, domain.BatchCheckResult]
}

func provideBatchCheckHandler() fx.Option {
	return fx.Options(
		fxscope.RegisterScope[BatchCheckScope](),
		fx.Provide(func(m batchCheckHandlerModule) batchCheckFunc { return m.handle }),
	)
}

func (m batchCheckHandlerModule) handle(ctx context.Context, req wire.InboundRequest) (wire.BatchCheckResponse, error) {
	s := BatchCheckScope{Req: req}
	ctx = scope.Enter(ctx, s)

	res, err := m.Result(ctx, s)
	if err != nil {
		return wire.BatchCheckResponse{}, fmt.Errorf("batch check: %w", err)
	}
	return wire.BatchCheckResponse{Result: res}, nil
}
