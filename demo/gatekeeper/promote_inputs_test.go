package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func TestPromotePayload_decodesStrictJSON(t *testing.T) {
	sut := buildWithFx[source.Source[PromoteScope, promotePayload]](t, providePromotePayload())
	s := PromoteScope{Req: wire.InboundRequest{
		Body: []byte(`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"prod"}}`),
	}}
	ctx := scope.Enter(t.Context(), s)

	got, err := sut(ctx, s)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := promotePayload{
		Release: &promoteReleasePayload{
			Initiator: "alice",
			Bundle:    &promoteBundlePayload{Refs: []string{"api@v1"}},
		},
		Destination: &promoteDestinationPayload{Env: "prod"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("promotePayload mismatch (-want +got):\n%s", diff)
	}
}

func TestPromotePayload_rejectsInvalidJSON(t *testing.T) {
	sut := buildWithFx[source.Source[PromoteScope, promotePayload]](t, providePromotePayload())
	s := PromoteScope{Req: wire.InboundRequest{Body: []byte(`{"unknown":1}`)}}
	ctx := scope.Enter(t.Context(), s)

	if _, err := sut(ctx, s); !errors.Is(err, domain.ErrInvalidRequest) {
		t.Fatalf("got err %v, want ErrInvalidRequest", err)
	}
}

type promoteInputsController struct {
	payload    promotePayload
	payloadErr error
}

func TestPromoteAuthor_extractsAndValidates(t *testing.T) {
	scopeToken := PromoteScope{}
	ctrl := &promoteInputsController{
		payload: promotePayload{Release: &promoteReleasePayload{Initiator: " bob "}},
	}
	sut := buildWithFx[source.Source[PromoteScope, domain.AuthorHandle]](t,
		providePromoteAuthor(),
		fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
	)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.AuthorHandle("bob"), got); diff != "" {
		t.Fatalf("AuthorHandle mismatch (-want +got):\n%s", diff)
	}
}

func TestPromoteAuthor_validationAndPayloadErrors(t *testing.T) {
	boom := errors.New("decode boom")
	cases := []struct {
		name       string
		payload    promotePayload
		payloadErr error
		wantErr    error
	}{
		{name: "payload error", payloadErr: boom, wantErr: boom},
		{name: "missing release", payload: promotePayload{}, wantErr: domain.ErrInvalidRequest},
		{name: "blank initiator", payload: promotePayload{Release: &promoteReleasePayload{Initiator: ""}}, wantErr: domain.ErrInvalidRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scopeToken := PromoteScope{}
			ctrl := &promoteInputsController{payload: tc.payload, payloadErr: tc.payloadErr}
			sut := buildWithFx[source.Source[PromoteScope, domain.AuthorHandle]](t,
				providePromoteAuthor(),
				fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
			)
			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestPromoteArtifacts_extractsAndValidates(t *testing.T) {
	scopeToken := PromoteScope{}
	ctrl := &promoteInputsController{
		payload: promotePayload{
			Release: &promoteReleasePayload{Bundle: &promoteBundlePayload{Refs: []string{"api@v1"}}},
		},
	}
	sut := buildWithFx[source.Source[PromoteScope, []domain.ArtifactID]](t,
		providePromoteArtifacts(),
		fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
	)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff([]domain.ArtifactID{"api@v1"}, got); diff != "" {
		t.Fatalf("ArtifactIDs mismatch (-want +got):\n%s", diff)
	}
}

func TestPromoteArtifacts_validationAndPayloadErrors(t *testing.T) {
	boom := errors.New("decode boom")
	cases := []struct {
		name       string
		payload    promotePayload
		payloadErr error
		wantErr    error
	}{
		{name: "payload error", payloadErr: boom, wantErr: boom},
		{name: "missing release", payload: promotePayload{}, wantErr: domain.ErrInvalidRequest},
		{name: "missing bundle", payload: promotePayload{Release: &promoteReleasePayload{}}, wantErr: domain.ErrInvalidRequest},
		{name: "empty refs", payload: promotePayload{Release: &promoteReleasePayload{Bundle: &promoteBundlePayload{}}}, wantErr: domain.ErrInvalidRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scopeToken := PromoteScope{}
			ctrl := &promoteInputsController{payload: tc.payload, payloadErr: tc.payloadErr}
			sut := buildWithFx[source.Source[PromoteScope, []domain.ArtifactID]](t,
				providePromoteArtifacts(),
				fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
			)
			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestPromoteRequestedEnv_handlesOptionalAndExplicitEnv(t *testing.T) {
	cases := []struct {
		name    string
		payload promotePayload
		want    RequestedEnv
	}{
		{name: "omitted destination", payload: promotePayload{}, want: ""},
		{name: "empty destination env", payload: promotePayload{Destination: &promoteDestinationPayload{Env: "  "}}, want: ""},
		{name: "explicit staging", payload: promotePayload{Destination: &promoteDestinationPayload{Env: "staging"}}, want: RequestedEnv(domain.EnvStaging)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scopeToken := PromoteScope{}
			ctrl := &promoteInputsController{payload: tc.payload}
			sut := buildWithFx[source.Source[PromoteScope, RequestedEnv]](t,
				providePromoteRequestedEnv(),
				fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
			)
			ctx := scope.Enter(t.Context(), scopeToken)
			got, err := sut(ctx, scopeToken)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("RequestedEnv mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestPromoteRequestedEnv_validationAndPayloadErrors(t *testing.T) {
	boom := errors.New("decode boom")
	cases := []struct {
		name       string
		payload    promotePayload
		payloadErr error
		wantErr    error
	}{
		{name: "payload error", payloadErr: boom, wantErr: boom},
		{name: "invalid env", payload: promotePayload{Destination: &promoteDestinationPayload{Env: "canary"}}, wantErr: domain.ErrInvalidRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scopeToken := PromoteScope{}
			ctrl := &promoteInputsController{payload: tc.payload, payloadErr: tc.payloadErr}
			sut := buildWithFx[source.Source[PromoteScope, RequestedEnv]](t,
				providePromoteRequestedEnv(),
				fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
			)
			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestPromoteTicket_extractsPathParameter(t *testing.T) {
	sut := buildWithFx[source.Source[PromoteScope, domain.TicketID]](t, providePromoteTicket())
	s := PromoteScope{Req: wire.InboundRequest{Path: map[string]string{PathParamTicketID: " REL-9001 "}}}
	ctx := scope.Enter(t.Context(), s)

	got, err := sut(ctx, s)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.TicketID("REL-9001"), got); diff != "" {
		t.Fatalf("TicketID mismatch (-want +got):\n%s", diff)
	}
}

func TestPromoteTicket_rejectsMissingPathParameter(t *testing.T) {
	sut := buildWithFx[source.Source[PromoteScope, domain.TicketID]](t, providePromoteTicket())
	cases := []struct {
		name string
		path map[string]string
	}{
		{name: "nil path map", path: nil},
		{name: "empty ticket_id", path: map[string]string{PathParamTicketID: "  "}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := PromoteScope{Req: wire.InboundRequest{Path: tc.path}}
			ctx := scope.Enter(t.Context(), s)
			if _, err := sut(ctx, s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}
}
