package gatekeeper

import (
	"errors"
	"net/http"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/collab/registry"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

// HTTPConfig optionally configures the HTTP transport layer.
type HTTPConfig struct {
	MaxBodyBytes int64
}

type httpHandlerIn struct {
	fx.In

	DryRun        *DryRunHandler
	Promote       *PromoteHandler
	CommitPromote *CommitPromoteHandler
	Config        HTTPConfig `optional:"true"`
}

func provideHTTPHandler() fx.Option {
	return fx.Provide(newHTTPHandler)
}

func newHTTPHandler(in httpHandlerIn) http.Handler {
	maxBody := in.Config.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = wire.DefaultMaxBodyBytes
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/dry-run", func(w http.ResponseWriter, r *http.Request) {
		req, err := wire.ReadInboundRequest(r, maxBody)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		decision, err := in.DryRun.Handle(r.Context(), req)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		wire.WriteJSON(w, http.StatusOK, wire.NewDryRunResponse(decision))
	})

	mux.HandleFunc("POST /v1/releases/{ticket_id}/promote", func(w http.ResponseWriter, r *http.Request) {
		req, err := wire.ReadInboundRequest(r, maxBody, PathParamTicketID)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		res, err := in.Promote.Handle(r.Context(), req)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		wire.WriteJSON(w, http.StatusOK, wire.NewPromoteResponse(res.Decision, res.Receipt))
	})

	mux.HandleFunc("POST /webhooks/git-tag", func(w http.ResponseWriter, r *http.Request) {
		req, err := wire.ReadInboundRequest(r, maxBody)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		res, err := in.CommitPromote.Handle(r.Context(), req)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		wire.WriteJSON(w, http.StatusOK, wire.NewPromoteResponse(res.Decision, res.Receipt))
	})

	return auth.HTTPMiddleware(mux)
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
	case errors.Is(err, registry.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, ledger.ErrAlreadyPromoted):
		status = http.StatusConflict
	}
	wire.WriteJSON(w, status, wire.ErrorResponse{Error: err.Error()})
}
