package conventional

import (
	"errors"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

func TestParseDryRunRequest(t *testing.T) {
	got, err := ParseDryRunRequest(wire.InboundRequest{
		Body: []byte(`{"change":{"author":" alice ","artifacts":[" api@v1 ","worker@v1"]},"target_track":" prod "}`),
	})
	if err != nil {
		t.Fatalf("ParseDryRunRequest: %v", err)
	}
	want := DryRunRequest{
		Author:    "alice",
		Artifacts: []domain.ArtifactID{"api@v1", "worker@v1"},
		Env:       domain.EnvProd,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("DryRunRequest mismatch (-want +got):\n%s", diff)
	}

	invalidBodies := []struct {
		name string
		body string
	}{
		{"malformed JSON", `{`},
		{"unknown field", `{"change":{"author":"alice","artifacts":["a"]},"target_track":"prod","extra":true}`},
		{"missing change", `{"target_track":"prod"}`},
		{"blank author", `{"change":{"author":" ","artifacts":["a"]},"target_track":"prod"}`},
		{"empty artifacts", `{"change":{"author":"alice","artifacts":[]},"target_track":"prod"}`},
		{"blank artifact entry", `{"change":{"author":"alice","artifacts":[" "]},"target_track":"prod"}`},
		{"invalid env", `{"change":{"author":"alice","artifacts":["a"]},"target_track":"qa"}`},
	}
	for _, tc := range invalidBodies {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseDryRunRequest(wire.InboundRequest{Body: []byte(tc.body)}); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("err = %v, want ErrInvalidRequest", err)
			}
		})
	}
}

func TestParsePromoteRequest(t *testing.T) {
	t.Run("with explicit destination env", func(t *testing.T) {
		got, err := ParsePromoteRequest(wire.InboundRequest{
			Body: []byte(`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"staging"}}`),
			Path: map[string]string{pathParamTicketID: " REL-1 "},
		})
		if err != nil {
			t.Fatalf("ParsePromoteRequest: %v", err)
		}
		want := PromoteRequest{
			Author:      "alice",
			Artifacts:   []domain.ArtifactID{"api@v1"},
			TicketID:    "REL-1",
			ExplicitEnv: domain.EnvStaging,
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("PromoteRequest mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("with omitted destination env", func(t *testing.T) {
		got, err := ParsePromoteRequest(wire.InboundRequest{
			Body: []byte(`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}}}`),
			Path: map[string]string{pathParamTicketID: "REL-2"},
		})
		if err != nil {
			t.Fatalf("ParsePromoteRequest: %v", err)
		}
		if got.ExplicitEnv != "" {
			t.Fatalf("ExplicitEnv = %q, want empty", got.ExplicitEnv)
		}
	})

	invalidCases := []struct {
		name string
		raw  wire.InboundRequest
	}{
		{"malformed JSON", wire.InboundRequest{Body: []byte(`{`), Path: map[string]string{pathParamTicketID: "REL-1"}}},
		{"unknown field", wire.InboundRequest{Body: []byte(`{"release":{"initiator":"a","bundle":{"refs":["x"]}},"extra":1}`), Path: map[string]string{pathParamTicketID: "REL-1"}}},
		{"missing release", wire.InboundRequest{Body: []byte(`{}`), Path: map[string]string{pathParamTicketID: "REL-1"}}},
		{"missing bundle", wire.InboundRequest{Body: []byte(`{"release":{"initiator":"a"}}`), Path: map[string]string{pathParamTicketID: "REL-1"}}},
		{"blank initiator", wire.InboundRequest{Body: []byte(`{"release":{"initiator":" ","bundle":{"refs":["x"]}}}`), Path: map[string]string{pathParamTicketID: "REL-1"}}},
		{"empty refs", wire.InboundRequest{Body: []byte(`{"release":{"initiator":"a","bundle":{"refs":[]}}}`), Path: map[string]string{pathParamTicketID: "REL-1"}}},
		{"blank ticket_id", wire.InboundRequest{Body: []byte(`{"release":{"initiator":"a","bundle":{"refs":["x"]}}}`), Path: map[string]string{pathParamTicketID: " "}}},
		{"invalid explicit env", wire.InboundRequest{Body: []byte(`{"release":{"initiator":"a","bundle":{"refs":["x"]}},"destination":{"env":"mars"}}`), Path: map[string]string{pathParamTicketID: "REL-1"}}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParsePromoteRequest(tc.raw); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("err = %v, want ErrInvalidRequest", err)
			}
		})
	}
}

func TestParseCommitPromoteRequest_andDeliveryID(t *testing.T) {
	t.Run("ignores unknown third-party fields and captures delivery header", func(t *testing.T) {
		got, err := ParseCommitPromoteRequest(wire.InboundRequest{
			Body:    []byte(`{"ref":"refs/tags/prod/v1.0.0","head_commit":{"id":"abc123"},"artifacts":["api@v1"],"repository":"acme/payments","pusher":{"name":"ci"}}`),
			Headers: http.Header{headerWebhookDelivery: []string{"CI-99"}},
		})
		if err != nil {
			t.Fatalf("ParseCommitPromoteRequest: %v", err)
		}
		want := CommitPromoteRequest{
			CommitSHA:  "abc123",
			Artifacts:  []domain.ArtifactID{"api@v1"},
			Env:        domain.EnvProd,
			DeliveryID: "CI-99",
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("CommitPromoteRequest mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("allows missing delivery header at parse time for lazy post-gate validation", func(t *testing.T) {
		got, err := ParseCommitPromoteRequest(wire.InboundRequest{
			Body: []byte(`{"ref":"refs/tags/staging/v2","head_commit":{"id":"abc"},"artifacts":["api@v1"]}`),
		})
		if err != nil {
			t.Fatalf("ParseCommitPromoteRequest: %v", err)
		}
		if got.DeliveryID != "" {
			t.Fatalf("DeliveryID = %q, want empty", got.DeliveryID)
		}
	})

	t.Run("ParseWebhookDeliveryID validates lazily", func(t *testing.T) {
		id, err := ParseWebhookDeliveryID(" CI-42 ")
		if err != nil || id != "CI-42" {
			t.Fatalf("got (%q, %v), want (CI-42, nil)", id, err)
		}
		if _, err := ParseWebhookDeliveryID("   "); !errors.Is(err, domain.ErrInvalidRequest) {
			t.Fatalf("blank delivery ID err = %v, want ErrInvalidRequest", err)
		}
	})

	invalidBodies := []struct {
		name string
		body string
	}{
		{"malformed JSON", `{`},
		{"missing head_commit", `{"ref":"refs/tags/prod/v1","artifacts":["a"]}`},
		{"blank head_commit.id", `{"ref":"refs/tags/prod/v1","head_commit":{"id":" "},"artifacts":["a"]}`},
		{"bad ref prefix", `{"ref":"refs/heads/main","head_commit":{"id":"abc"},"artifacts":["a"]}`},
		{"missing tag segment", `{"ref":"refs/tags/prod","head_commit":{"id":"abc"},"artifacts":["a"]}`},
		{"blank tag segment", `{"ref":"refs/tags/prod/  ","head_commit":{"id":"abc"},"artifacts":["a"]}`},
		{"invalid env in ref", `{"ref":"refs/tags/qa/v1","head_commit":{"id":"abc"},"artifacts":["a"]}`},
		{"empty artifacts", `{"ref":"refs/tags/prod/v1","head_commit":{"id":"abc"},"artifacts":[]}`},
	}
	for _, tc := range invalidBodies {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseCommitPromoteRequest(wire.InboundRequest{Body: []byte(tc.body)}); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("err = %v, want ErrInvalidRequest", err)
			}
		})
	}
}

func TestParseBatchCheckRequest(t *testing.T) {
	got, err := ParseBatchCheckRequest(wire.InboundRequest{
		Body: []byte(`{"author":" alice ","deployments":[{"env":"staging","artifacts":["api@v1"]},{"env":"prod","artifacts":["api@v1","web@v1"]}]}`),
	})
	if err != nil {
		t.Fatalf("ParseBatchCheckRequest: %v", err)
	}
	want := BatchCheckRequest{
		Author: "alice",
		Deployments: []DeploymentTarget{
			{Env: domain.EnvStaging, Artifacts: []domain.ArtifactID{"api@v1"}},
			{Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"api@v1", "web@v1"}},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("BatchCheckRequest mismatch (-want +got):\n%s", diff)
	}

	invalidBodies := []struct {
		name string
		body string
	}{
		{"malformed JSON", `{`},
		{"unknown field", `{"author":"alice","deployments":[{"env":"prod","artifacts":["a"]}],"extra":1}`},
		{"blank author", `{"author":" ","deployments":[{"env":"prod","artifacts":["a"]}]}`},
		{"empty deployments", `{"author":"alice","deployments":[]}`},
		{"invalid deployment env", `{"author":"alice","deployments":[{"env":"mars","artifacts":["a"]}]}`},
		{"empty deployment artifacts", `{"author":"alice","deployments":[{"env":"prod","artifacts":[]}]}`},
	}
	for _, tc := range invalidBodies {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseBatchCheckRequest(wire.InboundRequest{Body: []byte(tc.body)}); !errors.Is(err, domain.ErrInvalidRequest) {
				t.Fatalf("err = %v, want ErrInvalidRequest", err)
			}
		})
	}
}
