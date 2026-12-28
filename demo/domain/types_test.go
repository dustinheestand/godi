package domain

import (
	"errors"
	"testing"
)

func TestParseEnvironment_validValues(t *testing.T) {
	cases := []struct {
		raw  string
		want Environment
	}{
		{raw: "dev", want: EnvDev},
		{raw: "staging", want: EnvStaging},
		{raw: "prod", want: EnvProd},
		{raw: " prod ", want: EnvProd},
	}

	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ParseEnvironment(tc.raw)
			if err != nil {
				t.Fatalf("ParseEnvironment(%q): %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseEnvironment_rejectsInvalidValues(t *testing.T) {
	cases := []string{"", "production", "PROD", "qa"}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			if _, err := ParseEnvironment(raw); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("ParseEnvironment(%q) err = %v, want ErrInvalidRequest", raw, err)
			}
		})
	}
}

func TestTrustLevelString(t *testing.T) {
	cases := []struct {
		level TrustLevel
		want  string
	}{
		{TrustUntrusted, "untrusted"},
		{TrustStandard, "standard"},
		{TrustTrusted, "trusted"},
		{TrustMaintainer, "maintainer"},
		{TrustLevel(99), "unknown"},
	}

	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			if got := tc.level.String(); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTrustLevelTextMarshaling(t *testing.T) {
	cases := []struct {
		level TrustLevel
		text  string
	}{
		{TrustUntrusted, "untrusted"},
		{TrustStandard, "standard"},
		{TrustTrusted, "trusted"},
		{TrustMaintainer, "maintainer"},
	}

	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			gotBytes, err := tc.level.MarshalText()
			if err != nil {
				t.Fatalf("MarshalText: %v", err)
			}
			if string(gotBytes) != tc.text {
				t.Fatalf("MarshalText = %q, want %q", string(gotBytes), tc.text)
			}
			var decoded TrustLevel
			if err := decoded.UnmarshalText(gotBytes); err != nil {
				t.Fatalf("UnmarshalText: %v", err)
			}
			if decoded != tc.level {
				t.Fatalf("UnmarshalText = %v, want %v", decoded, tc.level)
			}
		})
	}

	var bad TrustLevel
	if err := bad.UnmarshalText([]byte("superadmin")); err == nil {
		t.Fatal("expected error unmarshaling invalid trust level")
	}
}
