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

func TestDryRunPayload_decodesStrictJSON(t *testing.T) {
	sut := buildWithFx[source.Source[DryRunScope, dryRunPayload]](t, provideDryRunPayload())
	s := DryRunScope{Req: wire.InboundRequest{
		Body: []byte(`{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod"}`),
	}}
	ctx := scope.Enter(t.Context(), s)

	got, err := sut(ctx, s)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := dryRunPayload{
		Change:      &dryRunChangePayload{Author: "alice", Artifacts: []string{"api@v1"}},
		TargetTrack: "prod",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("dryRunPayload mismatch (-want +got):\n%s", diff)
	}
}

func TestDryRunPayload_rejectsInvalidJSON(t *testing.T) {
	sut := buildWithFx[source.Source[DryRunScope, dryRunPayload]](t, provideDryRunPayload())
	cases := []struct {
		name string
		body string
	}{
		{name: "malformed", body: `{"change":`},
		{name: "unknown field", body: `{"unknown":true}`},
		{name: "empty", body: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := DryRunScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
			ctx := scope.Enter(t.Context(), s)
			if _, err := sut(ctx, s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}
}

type dryRunInputsController struct {
	payload    dryRunPayload
	payloadErr error
}

func TestDryRunAuthor_extractsAndValidates(t *testing.T) {
	scopeToken := DryRunScope{}
	ctrl := &dryRunInputsController{}
	sut := buildWithFx[source.Source[DryRunScope, domain.AuthorHandle]](t,
		provideDryRunAuthor(),
		fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
	)
	ctrl.payload = dryRunPayload{Change: &dryRunChangePayload{Author: " alice "}}

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.AuthorHandle("alice"), got); diff != "" {
		t.Fatalf("AuthorHandle mismatch (-want +got):\n%s", diff)
	}
}

func TestDryRunAuthor_validationAndPayloadErrors(t *testing.T) {
	boom := errors.New("decode boom")
	cases := []struct {
		name       string
		payload    dryRunPayload
		payloadErr error
		wantErr    error
	}{
		{name: "payload error", payloadErr: boom, wantErr: boom},
		{name: "missing change", payload: dryRunPayload{}, wantErr: domain.ErrInvalidRequest},
		{name: "blank author", payload: dryRunPayload{Change: &dryRunChangePayload{Author: "  "}}, wantErr: domain.ErrInvalidRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scopeToken := DryRunScope{}
			ctrl := &dryRunInputsController{payload: tc.payload, payloadErr: tc.payloadErr}
			sut := buildWithFx[source.Source[DryRunScope, domain.AuthorHandle]](t,
				provideDryRunAuthor(),
				fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
			)
			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestDryRunEnv_validatesEnvironment(t *testing.T) {
	scopeToken := DryRunScope{}
	ctrl := &dryRunInputsController{payload: dryRunPayload{TargetTrack: "staging"}}
	sut := buildWithFx[source.Source[DryRunScope, domain.Environment]](t,
		provideDryRunEnv(),
		fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
	)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.EnvStaging, got); diff != "" {
		t.Fatalf("Environment mismatch (-want +got):\n%s", diff)
	}
}

func TestDryRunEnv_validationAndPayloadErrors(t *testing.T) {
	boom := errors.New("decode boom")
	cases := []struct {
		name       string
		payload    dryRunPayload
		payloadErr error
		wantErr    error
	}{
		{name: "payload error", payloadErr: boom, wantErr: boom},
		{name: "invalid track", payload: dryRunPayload{TargetTrack: "production"}, wantErr: domain.ErrInvalidRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scopeToken := DryRunScope{}
			ctrl := &dryRunInputsController{payload: tc.payload, payloadErr: tc.payloadErr}
			sut := buildWithFx[source.Source[DryRunScope, domain.Environment]](t,
				provideDryRunEnv(),
				fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
			)
			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestDryRunArtifacts_validatesSlice(t *testing.T) {
	scopeToken := DryRunScope{}
	ctrl := &dryRunInputsController{
		payload: dryRunPayload{Change: &dryRunChangePayload{Artifacts: []string{"api@v1", " web@v1 "}}},
	}
	sut := buildWithFx[source.Source[DryRunScope, []domain.ArtifactID]](t,
		provideDryRunArtifacts(),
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

func TestDryRunArtifacts_validationAndPayloadErrors(t *testing.T) {
	boom := errors.New("decode boom")
	cases := []struct {
		name       string
		payload    dryRunPayload
		payloadErr error
		wantErr    error
	}{
		{name: "payload error", payloadErr: boom, wantErr: boom},
		{name: "missing change", payload: dryRunPayload{}, wantErr: domain.ErrInvalidRequest},
		{name: "empty artifacts", payload: dryRunPayload{Change: &dryRunChangePayload{}}, wantErr: domain.ErrInvalidRequest},
		{name: "blank entry", payload: dryRunPayload{Change: &dryRunChangePayload{Artifacts: []string{"api@v1", " "}}}, wantErr: domain.ErrInvalidRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scopeToken := DryRunScope{}
			ctrl := &dryRunInputsController{payload: tc.payload, payloadErr: tc.payloadErr}
			sut := buildWithFx[source.Source[DryRunScope, []domain.ArtifactID]](t,
				provideDryRunArtifacts(),
				fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.payload, &ctrl.payloadErr)),
			)
			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestDryRunBoundary_memoizesSingleJSONDecodeAcrossExtractors(t *testing.T) {
	type boundarySources struct {
		fx.In
		Author    source.Source[AuthorScope, domain.AuthorHandle]
		Env       source.Source[GateScope, domain.Environment]
		Artifacts source.Source[GateScope, []domain.ArtifactID]
	}
	suts := buildWithFx[boundarySources](t, boundaryInputsModule(), dryRunBoundaryModule())

	s := DryRunScope{Req: wire.InboundRequest{
		Body: []byte(`{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod"}`),
	}}
	rec := scope.NewRecorder()
	ctx := scope.WithTracer(scope.Enter(t.Context(), s), rec)

	var (
		author    domain.AuthorHandle
		env       domain.Environment
		artifacts []domain.ArtifactID
	)
	g := source.NewGroup(ctx)
	suts.Author.Fetch(g, s, &author)
	suts.Env.Fetch(g, s, &env)
	suts.Artifacts.Fetch(g, s, &artifacts)
	if err := g.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if author != "alice" || env != domain.EnvProd || len(artifacts) != 1 || artifacts[0] != "api@v1" {
		t.Fatalf("unexpected decoded values: (%q, %q, %v)", author, env, artifacts)
	}
	for _, st := range rec.Stats() {
		if st.Node == "dryRunPayload" {
			if st.Computes != 1 || st.CacheHits != 2 {
				t.Fatalf("dryRunPayload stats = %+v, want computes=1 hits=2", st)
			}
			return
		}
	}
	t.Fatal("expected dryRunPayload in trace stats")
}
