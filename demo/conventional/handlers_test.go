package conventional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

type stubGatekeeperService struct {
	lastCaller        domain.Caller
	lastDryRun        DryRunRequest
	lastPromote       PromoteRequest
	lastCommitPromote CommitPromoteRequest
	lastBatch         BatchCheckRequest
	calls             int

	dryRunRes  domain.GateDecision
	promoteRes PromoteResult
	commitRes  PromoteResult
	batchRes   domain.BatchCheckResult
	err        error
}

func (s *stubGatekeeperService) captureCaller(ctx context.Context) {
	if c, err := auth.CallerFromContext(ctx); err == nil {
		s.lastCaller = c
	}
}

func (s *stubGatekeeperService) DryRun(ctx context.Context, req DryRunRequest) (domain.GateDecision, error) {
	s.calls++
	s.captureCaller(ctx)
	s.lastDryRun = req
	return s.dryRunRes, s.err
}

func (s *stubGatekeeperService) Promote(ctx context.Context, req PromoteRequest) (PromoteResult, error) {
	s.calls++
	s.captureCaller(ctx)
	s.lastPromote = req
	return s.promoteRes, s.err
}

func (s *stubGatekeeperService) CommitPromote(ctx context.Context, req CommitPromoteRequest) (PromoteResult, error) {
	s.calls++
	s.captureCaller(ctx)
	s.lastCommitPromote = req
	return s.commitRes, s.err
}

func (s *stubGatekeeperService) BatchCheck(ctx context.Context, req BatchCheckRequest) (domain.BatchCheckResult, error) {
	s.calls++
	s.captureCaller(ctx)
	s.lastBatch = req
	return s.batchRes, s.err
}

func TestHTTPHandler_routesDecodeAndEncodeInIsolation(t *testing.T) {
	t.Run("POST /v1/dry-run", func(t *testing.T) {
		svc := &stubGatekeeperService{
			dryRunRes: domain.GateDecision{Allowed: true, TargetEnv: domain.EnvProd, Initiator: "alice"},
		}
		h := newHTTPHandler(svc, wire.DefaultMaxBodyBytes)
		req := httptest.NewRequest(http.MethodPost, "/v1/dry-run",
			strings.NewReader(`{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod"}`))
		req.Header.Set(auth.HeaderCallerSubject, "ci-bot")
		req.Header.Set(auth.HeaderCallerTeam, "platform")
		req.Header.Set(auth.HeaderCallerBot, "true")

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		wantCaller := domain.Caller{Subject: "ci-bot", Team: "platform", IsBot: true}
		if diff := cmp.Diff(wantCaller, svc.lastCaller); diff != "" {
			t.Fatalf("caller mismatch (-want +got):\n%s", diff)
		}
		wantReq := DryRunRequest{Author: "alice", Artifacts: []domain.ArtifactID{"api@v1"}, Env: domain.EnvProd}
		if diff := cmp.Diff(wantReq, svc.lastDryRun); diff != "" {
			t.Fatalf("request mismatch (-want +got):\n%s", diff)
		}
		var got wire.DryRunResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !got.Decision.Allowed || got.Decision.Initiator != "alice" {
			t.Fatalf("unexpected response: %+v", got)
		}
	})

	t.Run("POST /v1/releases/{ticket_id}/promote", func(t *testing.T) {
		svc := &stubGatekeeperService{
			promoteRes: PromoteResult{
				Decision: domain.GateDecision{Allowed: true, TargetEnv: domain.EnvStaging},
				Receipt:  &domain.PromotionReceipt{PromotionID: "promo-0001", TicketID: "REL-7"},
				Audit:    &domain.PromotionAudit{PromotionID: "promo-0001", EnvPromotionCount: 1},
			},
		}
		h := newHTTPHandler(svc, wire.DefaultMaxBodyBytes)
		req := httptest.NewRequest(http.MethodPost, "/v1/releases/REL-7/promote",
			strings.NewReader(`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}}}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		wantReq := PromoteRequest{Author: "alice", Artifacts: []domain.ArtifactID{"api@v1"}, TicketID: "REL-7"}
		if diff := cmp.Diff(wantReq, svc.lastPromote); diff != "" {
			t.Fatalf("request mismatch (-want +got):\n%s", diff)
		}
		var got wire.PromoteResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got.Receipt == nil || got.Receipt.TicketID != "REL-7" || got.Audit == nil || got.Audit.EnvPromotionCount != 1 {
			t.Fatalf("unexpected response: %+v", got)
		}
	})

	t.Run("POST /webhooks/git-tag", func(t *testing.T) {
		svc := &stubGatekeeperService{
			commitRes: PromoteResult{
				Decision: domain.GateDecision{Allowed: true, TargetEnv: domain.EnvProd},
				Receipt:  &domain.PromotionReceipt{PromotionID: "promo-0002", TicketID: "CI-55"},
			},
		}
		h := newHTTPHandler(svc, wire.DefaultMaxBodyBytes)
		req := httptest.NewRequest(http.MethodPost, "/webhooks/git-tag",
			strings.NewReader(`{"ref":"refs/tags/prod/v1","head_commit":{"id":"deadbeef"},"artifacts":["api@v1"],"extra":"ignored"}`))
		req.Header.Set(headerWebhookDelivery, "CI-55")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		wantReq := CommitPromoteRequest{
			CommitSHA:  "deadbeef",
			Artifacts:  []domain.ArtifactID{"api@v1"},
			Env:        domain.EnvProd,
			DeliveryID: "CI-55",
		}
		if diff := cmp.Diff(wantReq, svc.lastCommitPromote); diff != "" {
			t.Fatalf("request mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("POST /v1/deployments/batch-check", func(t *testing.T) {
		svc := &stubGatekeeperService{
			batchRes: domain.BatchCheckResult{Allowed: true, Initiator: "alice"},
		}
		h := newHTTPHandler(svc, wire.DefaultMaxBodyBytes)
		req := httptest.NewRequest(http.MethodPost, "/v1/deployments/batch-check",
			strings.NewReader(`{"author":"alice","deployments":[{"env":"prod","artifacts":["api@v1"]}]}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		wantReq := BatchCheckRequest{
			Author:      "alice",
			Deployments: []DeploymentTarget{{Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"api@v1"}}},
		}
		if diff := cmp.Diff(wantReq, svc.lastBatch); diff != "" {
			t.Fatalf("request mismatch (-want +got):\n%s", diff)
		}
		var got wire.BatchCheckResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !got.Result.Allowed || got.Result.Initiator != "alice" {
			t.Fatalf("unexpected response: %+v", got)
		}
	})
}

func TestHTTPHandler_rejectsInvalidOrOversizedBeforeCallingService(t *testing.T) {
	svc := &stubGatekeeperService{}
	h := newHTTPHandler(svc, 4)

	for _, path := range []string{"/v1/dry-run", "/v1/releases/REL-1/promote", "/webhooks/git-tag", "/v1/deployments/batch-check"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader("12345")))
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s oversized = %d, want 413", path, rec.Code)
		}
	}

	hNormal := newHTTPHandler(svc, wire.DefaultMaxBodyBytes)
	for _, path := range []string{"/v1/dry-run", "/v1/releases/REL-1/promote", "/webhooks/git-tag", "/v1/deployments/batch-check"} {
		rec := httptest.NewRecorder()
		hNormal.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader("{")))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s malformed = %d, want 400", path, rec.Code)
		}
	}
	if svc.calls != 0 {
		t.Fatalf("expected 0 service calls for invalid/oversized requests, got %d", svc.calls)
	}
}

func TestHTTPHandler_propagatesServiceErrorsAcrossAllEndpoints(t *testing.T) {
	cases := []struct {
		name       string
		path       string
		body       string
		err        error
		wantStatus int
	}{
		{
			name:       "dry-run unauthenticated",
			path:       "/v1/dry-run",
			body:       `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod"}`,
			err:        auth.ErrUnauthenticated,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "promote conflict",
			path:       "/v1/releases/REL-1/promote",
			body:       `{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"prod"}}`,
			err:        ledger.ErrAlreadyPromoted,
			wantStatus: http.StatusConflict,
		},
		{
			name:       "webhook not found",
			path:       "/webhooks/git-tag",
			body:       `{"ref":"refs/tags/prod/v1","head_commit":{"id":"abc"},"artifacts":["api@v1"]}`,
			err:        domain.ErrNotFound,
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "batch-check internal error",
			path:       "/v1/deployments/batch-check",
			body:       `{"author":"alice","deployments":[{"env":"prod","artifacts":["api@v1"]}]}`,
			err:        errors.New("boom"),
			wantStatus: http.StatusInternalServerError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &stubGatekeeperService{err: tc.err}
			h := newHTTPHandler(svc, wire.DefaultMaxBodyBytes)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body)))
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestHTTPStatusForError_mapsAllSentinels(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"body too large", fmt.Errorf("wrap: %w", wire.ErrBodyTooLarge), http.StatusRequestEntityTooLarge},
		{"invalid request", fmt.Errorf("wrap: %w", domain.ErrInvalidRequest), http.StatusBadRequest},
		{"unauthenticated", fmt.Errorf("wrap: %w", auth.ErrUnauthenticated), http.StatusUnauthorized},
		{"not found", fmt.Errorf("wrap: %w", domain.ErrNotFound), http.StatusNotFound},
		{"already promoted", fmt.Errorf("wrap: %w", ledger.ErrAlreadyPromoted), http.StatusConflict},
		{"unknown error", errors.New("unexpected"), http.StatusInternalServerError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := httpStatusForError(tc.err); got != tc.want {
				t.Fatalf("httpStatusForError(%v) = %d, want %d", tc.err, got, tc.want)
			}
		})
	}
}
