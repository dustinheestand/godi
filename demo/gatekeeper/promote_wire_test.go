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

type promoteWireSources struct {
	fx.In
	Author       source.Source[AuthorScope, domain.AuthorHandle]
	Artifacts    source.Source[GateScope, []domain.ArtifactID]
	RequestedEnv source.Source[PromoteScope, RequestedEnv]
	Ticket       source.Source[PromoteScope, domain.TicketID]
}

func setUpPromoteWire(t *testing.T) promoteWireSources {
	t.Helper()
	return buildWithFx[promoteWireSources](t, boundaryInputsModule(), promoteWireModule())
}

func TestPromoteWire_decodesFieldsAndPathTicket(t *testing.T) {
	suts := setUpPromoteWire(t)
	s := PromoteScope{Req: wire.InboundRequest{
		Path: map[string]string{PathParamTicketID: " REL-9001 "},
		Body: []byte(`{"release":{"initiator":" bob ","bundle":{"refs":["api@v1"]}},"destination":{"env":"staging"}}`),
	}}
	ctx := scope.Enter(t.Context(), s)

	author, err := suts.Author(ctx, s)
	if err != nil {
		t.Fatalf("Author: %v", err)
	}
	artifacts, err := suts.Artifacts(ctx, s)
	if err != nil {
		t.Fatalf("Artifacts: %v", err)
	}
	reqEnv, err := suts.RequestedEnv(ctx, s)
	if err != nil {
		t.Fatalf("RequestedEnv: %v", err)
	}
	ticket, err := suts.Ticket(ctx, s)
	if err != nil {
		t.Fatalf("Ticket: %v", err)
	}

	if diff := cmp.Diff(domain.AuthorHandle("bob"), author); diff != "" {
		t.Fatalf("AuthorHandle mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]domain.ArtifactID{"api@v1"}, artifacts); diff != "" {
		t.Fatalf("ArtifactIDs mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(RequestedEnv(domain.EnvStaging), reqEnv); diff != "" {
		t.Fatalf("RequestedEnv mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(domain.TicketID("REL-9001"), ticket); diff != "" {
		t.Fatalf("TicketID mismatch (-want +got):\n%s", diff)
	}
}

func TestPromoteWire_handlesOptionalDestinationEnv(t *testing.T) {
	suts := setUpPromoteWire(t)
	cases := []struct {
		name string
		body string
		want RequestedEnv
	}{
		{name: "omitted destination", body: `{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}}}`, want: ""},
		{name: "empty destination env", body: `{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"  "}}`, want: ""},
		{name: "explicit prod", body: `{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"prod"}}`, want: RequestedEnv(domain.EnvProd)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := PromoteScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
			got, err := suts.RequestedEnv(scope.Enter(t.Context(), s), s)
			if err != nil {
				t.Fatalf("RequestedEnv: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("RequestedEnv mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestPromoteWire_rejectsInvalidPayloadsAndTickets(t *testing.T) {
	suts := setUpPromoteWire(t)

	authorCases := []struct {
		name string
		body string
	}{
		{name: "unknown field", body: `{"unknown":1}`},
		{name: "missing release", body: `{}`},
		{name: "blank initiator", body: `{"release":{"initiator":"  "}}`},
	}
	for _, tc := range authorCases {
		t.Run("author/"+tc.name, func(t *testing.T) {
			s := PromoteScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
			if _, err := suts.Author(scope.Enter(t.Context(), s), s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}

	artifactCases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{`},
		{name: "missing release", body: `{}`},
		{name: "missing bundle", body: `{"release":{"initiator":"alice"}}`},
		{name: "empty refs", body: `{"release":{"initiator":"alice","bundle":{"refs":[]}}}`},
	}
	for _, tc := range artifactCases {
		t.Run("artifacts/"+tc.name, func(t *testing.T) {
			s := PromoteScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
			if _, err := suts.Artifacts(scope.Enter(t.Context(), s), s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}

	envCases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: `{`},
		{name: "invalid env", body: `{"destination":{"env":"canary"}}`},
	}
	for _, tc := range envCases {
		t.Run("env/"+tc.name, func(t *testing.T) {
			s := PromoteScope{Req: wire.InboundRequest{Body: []byte(tc.body)}}
			if _, err := suts.RequestedEnv(scope.Enter(t.Context(), s), s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}

	ticketCases := []struct {
		name string
		path map[string]string
	}{
		{name: "nil path map", path: nil},
		{name: "empty ticket_id", path: map[string]string{PathParamTicketID: "  "}},
	}
	for _, tc := range ticketCases {
		t.Run("ticket/"+tc.name, func(t *testing.T) {
			s := PromoteScope{Req: wire.InboundRequest{Path: tc.path}}
			if _, err := suts.Ticket(scope.Enter(t.Context(), s), s); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("got err %v, want ErrInvalidRequest", err)
			}
		})
	}
}
