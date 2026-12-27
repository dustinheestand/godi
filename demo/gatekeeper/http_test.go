package gatekeeper

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/collab/registry"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fakesource"
)

type httpRouterController struct {
	decisions      []fakesource.Entry[GateScope, domain.GateDecision]
	artifacts      []fakesource.Entry[GateScope, []domain.ArtifactID]
	promoteTickets []fakesource.Entry[PromoteScope, domain.TicketID]
	commitTickets  []fakesource.Entry[CommitPromoteScope, domain.TicketID]
	receipt        domain.PromotionReceipt
	recordErr      error
}

func setUpHTTPHandler(t *testing.T, extra ...fx.Option) (http.Handler, *httpRouterController) {
	t.Helper()
	ctrl := &httpRouterController{}
	var record RecordPromotionFunc = func(_ context.Context, _ RecordPromotionRequest) (domain.PromotionReceipt, error) {
		if ctrl.recordErr != nil {
			return domain.PromotionReceipt{}, ctrl.recordErr
		}
		return ctrl.receipt, nil
	}
	opts := []fx.Option{
		provideDryRunHandler(),
		providePromoteHandler(),
		provideCommitPromoteHandler(),
		provideHTTPHandler(),
		fx.Supply(
			fakesource.ProducingEntries(t, &ctrl.decisions),
			fakesource.ProducingEntries(t, &ctrl.artifacts),
			fakesource.ProducingEntries(t, &ctrl.promoteTickets),
			fakesource.ProducingEntries(t, &ctrl.commitTickets),
			record,
		),
	}
	opts = append(opts, extra...)
	return buildWithFx[http.Handler](t, opts...), ctrl
}

func TestHTTPHandler_routesAllThreeEndpoints(t *testing.T) {
	h, ctrl := setUpHTTPHandler(t)

	dryReq := httptest.NewRequest(http.MethodPost, "/v1/dry-run", strings.NewReader(`{"raw":1}`))
	dryScope := DryRunScope{Req: wire.InboundRequest{Body: []byte(`{"raw":1}`), Headers: http.Header{}}}
	ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
		{Scope: dryScope, Value: domain.GateDecision{Allowed: true, TargetEnv: domain.EnvProd, Initiator: "alice", InitiatorTrust: domain.TrustMaintainer}},
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, dryReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("dry-run status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var dryGot wire.DryRunResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &dryGot); err != nil {
		t.Fatalf("unmarshal dry-run: %v", err)
	}
	if !dryGot.Decision.Allowed || dryGot.Decision.InitiatorTrust != "maintainer" {
		t.Fatalf("unexpected dry-run response: %+v", dryGot)
	}

	promReq := httptest.NewRequest(http.MethodPost, "/v1/releases/REL-9/promote", strings.NewReader(`{"raw":2}`))
	promScope := PromoteScope{Req: wire.InboundRequest{
		Body:    []byte(`{"raw":2}`),
		Path:    map[string]string{PathParamTicketID: "REL-9"},
		Headers: http.Header{},
	}}
	ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
		{Scope: promScope, Value: domain.GateDecision{Allowed: true, TargetEnv: domain.EnvStaging}},
	}
	ctrl.artifacts = []fakesource.Entry[GateScope, []domain.ArtifactID]{
		{Scope: promScope, Value: []domain.ArtifactID{"api@v1"}},
	}
	ctrl.promoteTickets = []fakesource.Entry[PromoteScope, domain.TicketID]{
		{Scope: promScope, Value: "REL-9"},
	}
	ctrl.receipt = domain.PromotionReceipt{PromotionID: "promo-1", TicketID: "REL-9"}
	promRec := httptest.NewRecorder()
	h.ServeHTTP(promRec, promReq)
	if promRec.Code != http.StatusOK {
		t.Fatalf("promote status = %d, body = %s", promRec.Code, promRec.Body.String())
	}
	var promGot wire.PromoteResponse
	if err := json.Unmarshal(promRec.Body.Bytes(), &promGot); err != nil {
		t.Fatalf("unmarshal promote: %v", err)
	}
	if promGot.Receipt == nil || promGot.Receipt.PromotionID != "promo-1" {
		t.Fatalf("unexpected promote response: %+v", promGot)
	}

	ciReq := httptest.NewRequest(http.MethodPost, "/webhooks/git-tag", strings.NewReader(`{"raw":3}`))
	ciReq.Header.Set(HeaderWebhookDelivery, "CI-9")
	ciScope := CommitPromoteScope{Req: wire.InboundRequest{
		Body:    []byte(`{"raw":3}`),
		Headers: http.Header{HeaderWebhookDelivery: []string{"CI-9"}},
	}}
	ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
		{Scope: ciScope, Value: domain.GateDecision{Allowed: true, TargetEnv: domain.EnvProd}},
	}
	ctrl.artifacts = []fakesource.Entry[GateScope, []domain.ArtifactID]{
		{Scope: ciScope, Value: []domain.ArtifactID{"api@v1"}},
	}
	ctrl.commitTickets = []fakesource.Entry[CommitPromoteScope, domain.TicketID]{
		{Scope: ciScope, Value: "CI-9"},
	}
	ctrl.receipt = domain.PromotionReceipt{PromotionID: "promo-2", TicketID: "CI-9"}
	ciRec := httptest.NewRecorder()
	h.ServeHTTP(ciRec, ciReq)
	if ciRec.Code != http.StatusOK {
		t.Fatalf("commit-promote status = %d, body = %s", ciRec.Code, ciRec.Body.String())
	}
	var ciGot wire.PromoteResponse
	if err := json.Unmarshal(ciRec.Body.Bytes(), &ciGot); err != nil {
		t.Fatalf("unmarshal commit-promote: %v", err)
	}
	if ciGot.Receipt == nil || ciGot.Receipt.PromotionID != "promo-2" {
		t.Fatalf("unexpected commit-promote response: %+v", ciGot)
	}
}

func TestHTTPHandler_mapsErrorCategoriesToStatusCodes(t *testing.T) {
	cases := []struct {
		name       string
		path       string
		err        error
		wantStatus int
	}{
		{name: "invalid request -> 400", path: "/v1/dry-run", err: domain.ErrInvalidRequest, wantStatus: http.StatusBadRequest},
		{name: "unauthenticated -> 401", path: "/v1/dry-run", err: auth.ErrUnauthenticated, wantStatus: http.StatusUnauthorized},
		{name: "not found -> 404", path: "/v1/releases/REL-1/promote", err: registry.ErrNotFound, wantStatus: http.StatusNotFound},
		{name: "already promoted -> 409", path: "/webhooks/git-tag", err: ledger.ErrAlreadyPromoted, wantStatus: http.StatusConflict},
		{name: "unexpected -> 500", path: "/v1/dry-run", err: errors.New("db down"), wantStatus: http.StatusInternalServerError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, ctrl := setUpHTTPHandler(t)
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{}`))
			switch tc.path {
			case "/v1/dry-run":
				ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
					{Scope: DryRunScope{Req: wire.InboundRequest{Body: []byte(`{}`), Headers: http.Header{}}}, Err: tc.err},
				}
			case "/v1/releases/REL-1/promote":
				ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
					{Scope: PromoteScope{Req: wire.InboundRequest{
						Body:    []byte(`{}`),
						Path:    map[string]string{PathParamTicketID: "REL-1"},
						Headers: http.Header{},
					}}, Err: tc.err},
				}
			case "/webhooks/git-tag":
				ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
					{Scope: CommitPromoteScope{Req: wire.InboundRequest{Body: []byte(`{}`), Headers: http.Header{}}}, Err: tc.err},
				}
			}

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			var errResp wire.ErrorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
				t.Fatalf("unmarshal error response: %v", err)
			}
			if diff := cmp.Diff(true, errResp.Error != ""); diff != "" {
				t.Fatalf("expected non-empty error message")
			}
		})
	}
}

func TestHTTPHandler_rejectsOversizedBodiesWith413(t *testing.T) {
	paths := []string{"/v1/dry-run", "/v1/releases/REL-1/promote", "/webhooks/git-tag"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			h, _ := setUpHTTPHandler(t, fx.Supply(HTTPConfig{MaxBodyBytes: 4}))
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("123456789"))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want 413", rec.Code)
			}
		})
	}
}
