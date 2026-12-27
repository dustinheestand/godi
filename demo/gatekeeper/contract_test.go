package gatekeeper_test

import (
	"net/http"
	"testing"

	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/clock"
	"github.com/dustinheestand/godi/demo/contracttest"
	"github.com/dustinheestand/godi/demo/gatekeeper"
)

func TestContract_GodiImplementation(t *testing.T) {
	contracttest.Run(t, func(t *testing.T, deps contracttest.Deps) http.Handler {
		var handler http.Handler
		app := fxtest.New(t,
			fx.NopLogger,
			fx.Supply(
				deps.Artifacts,
				deps.Directory,
				deps.GitRepo,
				deps.Keystore,
				deps.PolicyFile,
				deps.Ledger,
				deps.Clock,
				gatekeeper.FreshnessConfig{MaxProdAge: deps.MaxProdAge},
				gatekeeper.HTTPConfig{MaxBodyBytes: deps.MaxBodyBytes},
			),
			auth.Module(),
			clock.Module(),
			gatekeeper.ServiceModule(),
			fx.Populate(&handler),
		)
		app.RequireStart()
		t.Cleanup(app.RequireStop)
		return handler
	})
}
