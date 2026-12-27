package conventional_test

import (
	"net/http"
	"testing"

	"github.com/dustinheestand/godi/demo/contracttest"
	"github.com/dustinheestand/godi/demo/conventional"
)

func TestContract_ConventionalImplementation(t *testing.T) {
	contracttest.Run(t, func(_ *testing.T, deps contracttest.Deps) http.Handler {
		svc := conventional.NewService(conventional.Config{
			Artifacts:    deps.Artifacts,
			Directory:    deps.Directory,
			GitRepo:      deps.GitRepo,
			Keystore:     deps.Keystore,
			PolicyFile:   deps.PolicyFile,
			Ledger:       deps.Ledger,
			Clock:        deps.Clock,
			MaxProdAge:   deps.MaxProdAge,
			MaxBodyBytes: deps.MaxBodyBytes,
		})
		return svc.HTTPHandler()
	})
}
