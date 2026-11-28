package gatekeeper

import (
	"context"
	"errors"
	"net/http"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/scope"
)

// HTTPConfig configures the HTTP transport layer.
type HTTPConfig struct {
	MaxBodyBytes int64
}

type httpHandlerIn struct {
	fx.In

	DryRun        dryRunFunc
	Promote       promoteFunc
	CommitPromote commitPromoteFunc
	BatchCheck    batchCheckFunc
	Config        HTTPConfig
}

func provideHTTPHandler() fx.Option {
	return fx.Provide(newHTTPHandler)
}

func newHTTPHandler(in httpHandlerIn) http.Handler {
	maxBody := in.Config.MaxBodyBytes

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/dry-run", jsonRoute(maxBody, in.DryRun))
	mux.HandleFunc("POST /v1/releases/{ticket_id}/promote", jsonRoute(maxBody, in.Promote, PathParamTicketID))
	mux.HandleFunc("POST /webhooks/git-tag", jsonRoute(maxBody, in.CommitPromote))
	mux.HandleFunc("POST /v1/deployments/batch-check", jsonRoute(maxBody, in.BatchCheck))
	return auth.HTTPMiddleware(mux)
}

func jsonRoute[Resp any](
	maxBody int64,
	fn func(context.Context, wire.InboundRequest) (Resp, error),
	pathKeys ...string,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, err := wire.ReadInboundRequest(r, maxBody, pathKeys...)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		ctx := scope.EnterKeyed[ArtifactEntityScope](r.Context())
		ctx = scope.EnterKeyed[AuthorEntityScope](ctx)
		resp, err := fn(ctx, req)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		wire.WriteJSON(w, http.StatusOK, resp)
	}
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
