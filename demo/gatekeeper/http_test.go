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
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

type httpRouterController struct {
	dryRunResp  wire.DryRunResponse
	dryRunErr   error
	promoteResp wire.PromoteResponse
	promoteErr  error
	commitResp  wire.PromoteResponse
	commitErr   error
	batchResp   wire.BatchCheckResponse
	batchErr    error
	lastReq     wire.InboundRequest
}

func setUpHTTPHandler(t *testing.T, cfg HTTPConfig) (http.Handler, *httpRouterController) {
	t.Helper()
	ctrl := &httpRouterController{}
	var (
		dryRun dryRunFunc = func(_ context.Context, req wire.InboundRequest) (wire.DryRunResponse, error) {
			ctrl.lastReq = req
			return ctrl.dryRunResp, ctrl.dryRunErr
		}
		promote promoteFunc = func(_ context.Context, req wire.InboundRequest) (wire.PromoteResponse, error) {
			ctrl.lastReq = req
			return ctrl.promoteResp, ctrl.promoteErr
		}
		commitPromote commitPromoteFunc = func(_ context.Context, req wire.InboundRequest) (wire.PromoteResponse, error) {
			ctrl.lastReq = req
			return ctrl.commitResp, ctrl.commitErr
		}
		batchCheck batchCheckFunc = func(_ context.Context, req wire.InboundRequest) (wire.BatchCheckResponse, error) {
			ctrl.lastReq = req
			return ctrl.batchResp, ctrl.batchErr
		}
	)
	return buildWithFx[http.Handler](t,
		provideHTTPHandler(),
		fx.Supply(dryRun, promote, commitPromote, batchCheck, cfg),
	), ctrl
}

func TestHTTPHandler_routesAllFourEndpoints(t *testing.T) {
	h, ctrl := setUpHTTPHandler(t, HTTPConfig{MaxBodyBytes: wire.DefaultMaxBodyBytes})

	ctrl.dryRunResp = wire.DryRunResponse{
		Decision: domain.GateDecision{Allowed: true, TargetEnv: domain.EnvProd, Initiator: "alice", InitiatorTrust: domain.TrustMaintainer},
	}
	dryRec := httptest.NewRecorder()
	h.ServeHTTP(dryRec, httptest.NewRequest(http.MethodPost, "/v1/dry-run", strings.NewReader(`{"raw":1}`)))
	if dryRec.Code != http.StatusOK {
		t.Fatalf("dry-run status = %d, body = %s", dryRec.Code, dryRec.Body.String())
	}
	var dryGot wire.DryRunResponse
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dryGot); err != nil {
		t.Fatalf("unmarshal dry-run: %v", err)
	}
	if diff := cmp.Diff(ctrl.dryRunResp, dryGot); diff != "" {
		t.Fatalf("DryRunResponse mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wire.InboundRequest{Body: []byte(`{"raw":1}`), Headers: http.Header{}}, ctrl.lastReq); diff != "" {
		t.Fatalf("dry-run InboundRequest mismatch (-want +got):\n%s", diff)
	}

	ctrl.promoteResp = wire.PromoteResponse{
		Decision: domain.GateDecision{Allowed: true, TargetEnv: domain.EnvStaging},
		Receipt:  &domain.PromotionReceipt{PromotionID: "promo-1", TicketID: "REL-9"},
	}
	promRec := httptest.NewRecorder()
	h.ServeHTTP(promRec, httptest.NewRequest(http.MethodPost, "/v1/releases/REL-9/promote", strings.NewReader(`{"raw":2}`)))
	if promRec.Code != http.StatusOK {
		t.Fatalf("promote status = %d, body = %s", promRec.Code, promRec.Body.String())
	}
	var promGot wire.PromoteResponse
	if err := json.Unmarshal(promRec.Body.Bytes(), &promGot); err != nil {
		t.Fatalf("unmarshal promote: %v", err)
	}
	if diff := cmp.Diff(ctrl.promoteResp, promGot); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	wantPromReq := wire.InboundRequest{
		Body:    []byte(`{"raw":2}`),
		Path:    map[string]string{PathParamTicketID: "REL-9"},
		Headers: http.Header{},
	}
	if diff := cmp.Diff(wantPromReq, ctrl.lastReq); diff != "" {
		t.Fatalf("promote InboundRequest mismatch (-want +got):\n%s", diff)
	}

	ctrl.commitResp = wire.PromoteResponse{
		Decision: domain.GateDecision{Allowed: true, TargetEnv: domain.EnvProd},
		Receipt:  &domain.PromotionReceipt{PromotionID: "promo-2", TicketID: "CI-9"},
	}
	ciReq := httptest.NewRequest(http.MethodPost, "/webhooks/git-tag", strings.NewReader(`{"raw":3}`))
	ciReq.Header.Set(HeaderWebhookDelivery, "CI-9")
	ciRec := httptest.NewRecorder()
	h.ServeHTTP(ciRec, ciReq)
	if ciRec.Code != http.StatusOK {
		t.Fatalf("commit-promote status = %d, body = %s", ciRec.Code, ciRec.Body.String())
	}
	var ciGot wire.PromoteResponse
	if err := json.Unmarshal(ciRec.Body.Bytes(), &ciGot); err != nil {
		t.Fatalf("unmarshal commit-promote: %v", err)
	}
	if diff := cmp.Diff(ctrl.commitResp, ciGot); diff != "" {
		t.Fatalf("commit-promote PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	wantCIReq := wire.InboundRequest{
		Body:    []byte(`{"raw":3}`),
		Headers: http.Header{HeaderWebhookDelivery: []string{"CI-9"}},
	}
	if diff := cmp.Diff(wantCIReq, ctrl.lastReq); diff != "" {
		t.Fatalf("commit-promote InboundRequest mismatch (-want +got):\n%s", diff)
	}

	ctrl.batchResp = wire.BatchCheckResponse{
		Result: domain.BatchCheckResult{Allowed: true, Initiator: "alice", InitiatorTrust: domain.TrustMaintainer},
	}
	batchRec := httptest.NewRecorder()
	h.ServeHTTP(batchRec, httptest.NewRequest(http.MethodPost, "/v1/deployments/batch-check", strings.NewReader(`{"raw":4}`)))
	if batchRec.Code != http.StatusOK {
		t.Fatalf("batch-check status = %d, body = %s", batchRec.Code, batchRec.Body.String())
	}
	var batchGot wire.BatchCheckResponse
	if err := json.Unmarshal(batchRec.Body.Bytes(), &batchGot); err != nil {
		t.Fatalf("unmarshal batch-check: %v", err)
	}
	if diff := cmp.Diff(ctrl.batchResp, batchGot); diff != "" {
		t.Fatalf("BatchCheckResponse mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wire.InboundRequest{Body: []byte(`{"raw":4}`), Headers: http.Header{}}, ctrl.lastReq); diff != "" {
		t.Fatalf("batch-check InboundRequest mismatch (-want +got):\n%s", diff)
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
		{name: "not found -> 404", path: "/v1/releases/REL-1/promote", err: domain.ErrNotFound, wantStatus: http.StatusNotFound},
		{name: "already promoted -> 409", path: "/webhooks/git-tag", err: ledger.ErrAlreadyPromoted, wantStatus: http.StatusConflict},
		{name: "unexpected -> 500", path: "/v1/dry-run", err: errors.New("db down"), wantStatus: http.StatusInternalServerError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, ctrl := setUpHTTPHandler(t, HTTPConfig{MaxBodyBytes: wire.DefaultMaxBodyBytes})
			ctrl.dryRunErr = tc.err
			ctrl.promoteErr = tc.err
			ctrl.commitErr = tc.err
			ctrl.batchErr = tc.err

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{}`)))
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
	paths := []string{"/v1/dry-run", "/v1/releases/REL-1/promote", "/webhooks/git-tag", "/v1/deployments/batch-check"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			h, _ := setUpHTTPHandler(t, HTTPConfig{MaxBodyBytes: 4})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader("123456789")))
			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want 413", rec.Code)
			}
		})
	}
}
