package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type dryRunWireSources struct {
	fx.In
	Author    source.Source[AuthorScope, domain.AuthorHandle]
	Env       source.Source[GateScope, domain.Environment]
	Artifacts source.Source[GateScope, []domain.ArtifactID]
}

func setUpDryRunWire(t *testing.T) dryRunWireSources {
	t.Helper()
	return buildWithFx[dryRunWireSources](t, boundaryInputsModule(), dryRunWireModule())
}

func TestDryRunWire_decodesFieldsAndMemoizesSingleJSONDecode(t *testing.T) {
	suts := setUpDryRunWire(t)
	s := DryRunScope{Req: wire.InboundRequest{
		Body: []byte(`{"change":{"author":" alice ","artifacts":["api@v1"," web@v1 "]},"target_track":"staging"}`),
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
	if diff := cmp.Diff(domain.AuthorHandle("alice"), author); diff != "" {
		t.Fatalf("AuthorHandle mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(domain.EnvStaging, env); diff != "" {
		t.Fatalf("Environment mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]domain.ArtifactID{"api@v1", "web@v1"}, artifacts); diff != "" {
		t.Fatalf("ArtifactIDs mismatch (-want +got):\n%s", diff)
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

func TestDryRunWire_rejectsInvalidPayloads(t *testing.T) {
	suts := setUpDryRunWire(t)

	authorCases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{"change":`},
		{name: "unknown field", body: `{"unknown":true}`},
		{name: "empty body", body: ""},
		{name: "missing change", body: `{"target_track":"prod"}`},
		{name: "blank author", body: `{"change":{"author":"  ","artifacts":["api@v1"]},"target_track":"prod"}`},
	}
	for _, tc := range authorCases {
		t.Run("author/"+tc.name, func(t *testing.T) {
			s := DryRunScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
			if _, err := suts.Author(scope.Enter(t.Context(), s), s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}

	envCases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{`},
		{name: "invalid track", body: `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"production"}`},
	}
	for _, tc := range envCases {
		t.Run("env/"+tc.name, func(t *testing.T) {
			s := DryRunScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
			if _, err := suts.Env(scope.Enter(t.Context(), s), s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}

	artifactCases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{`},
		{name: "missing change", body: `{"target_track":"prod"}`},
		{name: "empty artifacts", body: `{"change":{"author":"alice","artifacts":[]},"target_track":"prod"}`},
		{name: "blank entry", body: `{"change":{"author":"alice","artifacts":["api@v1"," "]},"target_track":"prod"}`},
	}
	for _, tc := range artifactCases {
		t.Run("artifacts/"+tc.name, func(t *testing.T) {
			s := DryRunScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
			if _, err := suts.Artifacts(scope.Enter(t.Context(), s), s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}
}
