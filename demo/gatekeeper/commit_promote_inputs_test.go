package gatekeeper

import (
	"errors"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func TestCommitPromotePayload_ignoresUnknownWebhookFields(t *testing.T) {
	sut := buildWithFx[source.Source[CommitPromoteScope, commitWebhookPayload]](t, provideCommitPromotePayload())
	s := CommitPromoteScope{Req: wire.InboundRequest{
		Body: []byte(`{"ref":"refs/tags/prod/v2.4.0","head_commit":{"id":"deadbeef"},"artifacts":["api@v1"],"repository":"acme/payments","sender":{"login":"ci-bot"}}`),
	}}
	ctx := scope.Enter(t.Context(), s)

	got, err := sut(ctx, s)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := commitWebhookPayload{
		Ref:        "refs/tags/prod/v2.4.0",
		HeadCommit: &commitWebhookHead{ID: "deadbeef"},
		Artifacts:  []string{"api@v1"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("commitWebhookPayload mismatch (-want +got):\n%s", diff)
	}
}

func TestCommitPromotePayload_rejectsMalformedJSON(t *testing.T) {
	sut := buildWithFx[source.Source[CommitPromoteScope, commitWebhookPayload]](t, provideCommitPromotePayload())
	s := CommitPromoteScope{Req: wire.InboundRequest{Body: []byte(`{"ref":`)}}
	ctx := scope.Enter(t.Context(), s)

	if _, err := sut(ctx, s); !errors.Is(err, domain.ErrInvalidRequest) {
		t.Fatalf("got err %v, want ErrInvalidRequest", err)
	}
}

type commitPromoteInputsController struct {
	payload    commitWebhookPayload
	payloadErr error
}

func TestCommitPromoteSHA_extractsAndValidates(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	ctrl := &commitPromoteInputsController{
		payload: commitWebhookPayload{HeadCommit: &commitWebhookHead{ID: " deadbeef "}},
	}
	sut := buildWithFx[source.Source[CommitPromoteScope, domain.CommitSHA]](t,
		provideCommitPromoteSHA(),
		fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
	)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.CommitSHA("deadbeef"), got); diff != "" {
		t.Fatalf("CommitSHA mismatch (-want +got):\n%s", diff)
	}
}

func TestCommitPromoteSHA_validationAndPayloadErrors(t *testing.T) {
	boom := errors.New("decode boom")
	cases := []struct {
		name       string
		payload    commitWebhookPayload
		payloadErr error
		wantErr    error
	}{
		{name: "payload error", payloadErr: boom, wantErr: boom},
		{name: "missing head_commit", payload: commitWebhookPayload{}, wantErr: domain.ErrInvalidRequest},
		{name: "blank id", payload: commitWebhookPayload{HeadCommit: &commitWebhookHead{ID: "  "}}, wantErr: domain.ErrInvalidRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scopeToken := CommitPromoteScope{}
			ctrl := &commitPromoteInputsController{payload: tc.payload, payloadErr: tc.payloadErr}
			sut := buildWithFx[source.Source[CommitPromoteScope, domain.CommitSHA]](t,
				provideCommitPromoteSHA(),
				fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
			)
			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestCommitPromoteEnv_parsesTagRef(t *testing.T) {
	cases := []struct {
		ref  string
		want domain.Environment
	}{
		{ref: "refs/tags/prod/v2.4.0", want: domain.EnvProd},
		{ref: "refs/tags/staging/2026-11-28/rc1", want: domain.EnvStaging},
		{ref: "refs/tags/dev/smoke", want: domain.EnvDev},
	}

	for _, tc := range cases {
		t.Run(tc.ref, func(t *testing.T) {
			scopeToken := CommitPromoteScope{}
			ctrl := &commitPromoteInputsController{payload: commitWebhookPayload{Ref: tc.ref}}
			sut := buildWithFx[source.Source[CommitPromoteScope, domain.Environment]](t,
				provideCommitPromoteEnv(),
				fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
			)
			ctx := scope.Enter(t.Context(), scopeToken)
			got, err := sut(ctx, scopeToken)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("Environment mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCommitPromoteEnv_validationAndPayloadErrors(t *testing.T) {
	boom := errors.New("decode boom")
	cases := []struct {
		name       string
		payload    commitWebhookPayload
		payloadErr error
		wantErr    error
	}{
		{name: "payload error", payloadErr: boom, wantErr: boom},
		{name: "branch ref not tag", payload: commitWebhookPayload{Ref: "refs/heads/main"}, wantErr: domain.ErrInvalidRequest},
		{name: "missing tag segment", payload: commitWebhookPayload{Ref: "refs/tags/prod"}, wantErr: domain.ErrInvalidRequest},
		{name: "empty tag after slash", payload: commitWebhookPayload{Ref: "refs/tags/prod/"}, wantErr: domain.ErrInvalidRequest},
		{name: "unknown env in tag", payload: commitWebhookPayload{Ref: "refs/tags/qa/v1.0.0"}, wantErr: domain.ErrInvalidRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scopeToken := CommitPromoteScope{}
			ctrl := &commitPromoteInputsController{payload: tc.payload, payloadErr: tc.payloadErr}
			sut := buildWithFx[source.Source[CommitPromoteScope, domain.Environment]](t,
				provideCommitPromoteEnv(),
				fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
			)
			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestCommitPromoteArtifacts_extractsAndValidates(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	ctrl := &commitPromoteInputsController{payload: commitWebhookPayload{Artifacts: []string{"api@v1", "web@v1"}}}
	sut := buildWithFx[source.Source[CommitPromoteScope, []domain.ArtifactID]](t,
		provideCommitPromoteArtifacts(),
		fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
	)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff([]domain.ArtifactID{"api@v1", "web@v1"}, got); diff != "" {
		t.Fatalf("ArtifactIDs mismatch (-want +got):\n%s", diff)
	}
}

func TestCommitPromoteArtifacts_validationAndPayloadErrors(t *testing.T) {
	boom := errors.New("decode boom")
	cases := []struct {
		name       string
		payload    commitWebhookPayload
		payloadErr error
		wantErr    error
	}{
		{name: "payload error", payloadErr: boom, wantErr: boom},
		{name: "empty artifacts", payload: commitWebhookPayload{}, wantErr: domain.ErrInvalidRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scopeToken := CommitPromoteScope{}
			ctrl := &commitPromoteInputsController{payload: tc.payload, payloadErr: tc.payloadErr}
			sut := buildWithFx[source.Source[CommitPromoteScope, []domain.ArtifactID]](t,
				provideCommitPromoteArtifacts(),
				fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
			)
			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestCommitPromoteTicket_extractsHeader(t *testing.T) {
	sut := buildWithFx[source.Source[CommitPromoteScope, domain.TicketID]](t, provideCommitPromoteTicket())
	s := CommitPromoteScope{Req: wire.InboundRequest{
		Headers: http.Header{HeaderWebhookDelivery: []string{" CI-9002 "}},
	}}
	ctx := scope.Enter(t.Context(), s)

	got, err := sut(ctx, s)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.TicketID("CI-9002"), got); diff != "" {
		t.Fatalf("TicketID mismatch (-want +got):\n%s", diff)
	}
}

func TestCommitPromoteTicket_rejectsMissingHeader(t *testing.T) {
	sut := buildWithFx[source.Source[CommitPromoteScope, domain.TicketID]](t, provideCommitPromoteTicket())
	cases := []struct {
		name    string
		headers http.Header
	}{
		{name: "nil headers", headers: nil},
		{name: "blank header", headers: http.Header{HeaderWebhookDelivery: []string{"  "}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := CommitPromoteScope{Req: wire.InboundRequest{Headers: tc.headers}}
			ctx := scope.Enter(t.Context(), s)
			if _, err := sut(ctx, s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}
}
