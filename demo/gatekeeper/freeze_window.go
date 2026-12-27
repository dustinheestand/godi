package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/policyfile"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
)

func provideFreezeWindow() fx.Option {
	return fx.Provide(scope.Scoped(freezeWindowModule.produce, scope.WithName("freezeWindow")))
}

// freezeWindowModule reads the live deployment freeze window from disk via
// policyfile.Store once per GateScope request (singleflight-memoized across
// all artifacts in a bundle, yet re-read fresh on subsequent requests).
type freezeWindowModule struct {
	fx.In

	PolicyFile *policyfile.Store `optional:"true"`
}

func (m freezeWindowModule) produce(ctx context.Context, _ GateScope) (domain.FreezeWindow, error) {
	if m.PolicyFile == nil {
		return domain.FreezeWindow{}, nil
	}
	w, err := m.PolicyFile.ReadFreezeWindow(ctx)
	if err != nil {
		return domain.FreezeWindow{}, fmt.Errorf("producing freezeWindow: %w", err)
	}
	return w, nil
}
