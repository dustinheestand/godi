package gatekeeper

import (
	"errors"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type commitPromoteWireSources struct {
	fx.In
	SHA       source.Source[CommitPromoteScope, domain.CommitSHA]
	Env       source.Source[GateScope, domain.Environment]
	Artifacts source.Source[GateScope, []domain.ArtifactID]
	Ticket    source.Source[CommitPromoteScope, domain.TicketID]
}

func setUpCommitPromoteWire(t *testing.T) commitPromoteWireSources {
	t.Helper()
	return buildWithFx[commitPromoteWireSources](t, boundaryInputsModule(), commitPromoteWireModule())
}

func TestCommitPromoteWire_decodesPermissiveWebhookAndHeader(t *testing.T) {
	suts := setUpCommitPromoteWire(t)
	s := CommitPromoteScope{Req: wire.InboundRequest{
		Headers: http.Header{HeaderWebhookDelivery: []string{" CI-9002 "}},
		Body:    []byte(`{"ref":"refs/tags/prod/v2.4.0","head_commit":{"id":" deadbeef "},"artifacts":["api@v1","web@v1"],"repository":"acme/payments","sender":{"login":"ci-bot"}}`),
	}}
	ctx := scope.Enter(t.Context(), s)

	sha, err := suts.SHA(ctx, s)
	if err != nil {
		t.Fatalf("SHA: %v", err)
	}
	env, err := suts.Env(ctx, s)
	if err != nil {
		t.Fatalf("Env: %v", err)
	}
	artifacts, err := suts.Artifacts(ctx, s)
	if err != nil {
		t.Fatalf("Artifacts: %v", err)
	}
	ticket, err := suts.Ticket(ctx, s)
	if err != nil {
		t.Fatalf("Ticket: %v", err)
	}

	if diff := cmp.Diff(domain.CommitSHA("deadbeef"), sha); diff != "" {
		t.Fatalf("CommitSHA mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(domain.EnvProd, env); diff != "" {
		t.Fatalf("Environment mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]domain.ArtifactID{"api@v1", "web@v1"}, artifacts); diff != "" {
		t.Fatalf("ArtifactIDs mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(domain.TicketID("CI-9002"), ticket); diff != "" {
		t.Fatalf("TicketID mismatch (-want +got):\n%s", diff)
	}
}

func TestCommitPromoteWire_parsesTagRefEnvironments(t *testing.T) {
	suts := setUpCommitPromoteWire(t)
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
			s := CommitPromoteScope{Req: wire.InboundRequest{Body: []byte(`{"ref":"` + tc.ref + `"}`)}}
			got, err := suts.Env(scope.Enter(t.Context(), s), s)
			if err != nil {
				t.Fatalf("Env: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("Environment mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCommitPromoteWire_rejectsInvalidPayloadsAndHeaders(t *testing.T) {
	suts := setUpCommitPromoteWire(t)

	shaCases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{"ref":`},
		{name: "missing head_commit", body: `{}`},
		{name: "blank id", body: `{"head_commit":{"id":"  "}}`},
	}
	for _, tc := range shaCases {
		t.Run("sha/"+tc.name, func(t *testing.T) {
			s := CommitPromoteScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
			if _, err := suts.SHA(scope.Enter(t.Context(), s), s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}

	envCases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{`},
		{name: "branch ref not tag", body: `{"ref":"refs/heads/main"}`},
		{name: "missing tag segment", body: `{"ref":"refs/tags/prod"}`},
		{name: "empty tag after slash", body: `{"ref":"refs/tags/prod/"}`},
		{name: "unknown env in tag", body: `{"ref":"refs/tags/qa/v1.0.0"}`},
	}
	for _, tc := range envCases {
		t.Run("env/"+tc.name, func(t *testing.T) {
			s := CommitPromoteScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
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
		{name: "empty artifacts", body: `{}`},
	}
	for _, tc := range artifactCases {
		t.Run("artifacts/"+tc.name, func(t *testing.T) {
			s := CommitPromoteScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
			if _, err := suts.Artifacts(scope.Enter(t.Context(), s), s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}

	ticketCases := []struct {
		name    string
		headers http.Header
	}{
		{name: "nil headers", headers: nil},
		{name: "blank header", headers: http.Header{HeaderWebhookDelivery: []string{"  "}}},
	}
	for _, tc := range ticketCases {
		t.Run("ticket/"+tc.name, func(t *testing.T) {
			s := CommitPromoteScope{Req: wire.InboundRequest{Headers: tc.headers}}
			if _, err := suts.Ticket(scope.Enter(t.Context(), s), s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}
}
