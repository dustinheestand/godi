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

type batchCheckWireSources struct {
	fx.In
	Author  source.Source[AuthorScope, domain.AuthorHandle]
	Targets source.Source[BatchCheckScope, []DeploymentTarget]
}

func setUpBatchCheckWire(t *testing.T) batchCheckWireSources {
	t.Helper()
	return buildWithFx[batchCheckWireSources](t, boundaryInputsModule(), batchCheckWireModule())
}

func TestBatchCheckWire_decodesFieldsAndMemoizesSingleJSONDecode(t *testing.T) {
	suts := setUpBatchCheckWire(t)
	s := BatchCheckScope{Req: wire.InboundRequest{
		Body: []byte(`{"author":" alice ","deployments":[{"env":"staging","artifacts":["api@v1"," web@v1 "]},{"env":"prod","artifacts":["worker@v1"]}]}`),
	}}
	rec := scope.NewRecorder()
	ctx := scope.WithTracer(scope.Enter(t.Context(), s), rec)

	var (
		author  domain.AuthorHandle
		targets []DeploymentTarget
	)
	g := source.NewGroup(ctx)
	suts.Author.Fetch(g, s, &author)
	suts.Targets.Fetch(g, s, &targets)
	if err := g.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if diff := cmp.Diff(domain.AuthorHandle("alice"), author); diff != "" {
		t.Fatalf("author mismatch (-want +got):\n%s", diff)
	}
	wantTargets := []DeploymentTarget{
		{Env: domain.EnvStaging, Artifacts: []domain.ArtifactID{"api@v1", "web@v1"}},
		{Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"worker@v1"}},
	}
	if diff := cmp.Diff(wantTargets, targets); diff != "" {
		t.Fatalf("targets mismatch (-want +got):\n%s", diff)
	}
	for _, st := range rec.Stats() {
		if st.Node == "batchCheckPayload" && st.Computes != 1 {
			t.Fatalf("expected 1 singleflight JSON decode, got %+v", st)
		}
	}
}

func TestBatchCheckWire_rejectsInvalidAuthorPayloads(t *testing.T) {
	suts := setUpBatchCheckWire(t)
	cases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{`},
		{name: "unknown field", body: `{"author":"alice","deployments":[{"env":"prod","artifacts":["a"]}],"extra":1}`},
		{name: "blank author", body: `{"author":"   ","deployments":[{"env":"prod","artifacts":["a"]}]}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := BatchCheckScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
			ctx := scope.Enter(t.Context(), s)
			if _, err := suts.Author(ctx, s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("Author err = %v, want ErrInvalidRequest", err)
			}
		})
	}
}

func TestBatchCheckWire_rejectsInvalidDeploymentTargets(t *testing.T) {
	suts := setUpBatchCheckWire(t)
	cases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{`},
		{name: "missing deployments", body: `{"author":"alice"}`},
		{name: "empty deployments", body: `{"author":"alice","deployments":[]}`},
		{name: "invalid env", body: `{"author":"alice","deployments":[{"env":"production","artifacts":["a"]}]}`},
		{name: "empty artifacts", body: `{"author":"alice","deployments":[{"env":"prod","artifacts":[]}]}`},
		{name: "blank artifact item", body: `{"author":"alice","deployments":[{"env":"prod","artifacts":["  "]}]}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := BatchCheckScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
			ctx := scope.Enter(t.Context(), s)
			if _, err := suts.Targets(ctx, s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("Targets err = %v, want ErrInvalidRequest", err)
			}
		})
	}
}
