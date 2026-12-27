package auth

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

func setUpCallerAmbient(t *testing.T) source.Ambient[domain.Caller] {
	t.Helper()
	var sut source.Ambient[domain.Caller]
	app := fxtest.New(t,
		fx.NopLogger,
		Module(),
		fx.Populate(&sut),
	)
	app.RequireStart()
	t.Cleanup(app.RequireStop)
	return sut
}

func TestCallerAmbient_extractsCaller(t *testing.T) {
	sut := setUpCallerAmbient(t)
	want := domain.Caller{Subject: "releng-bot", Team: "release", IsBot: true}

	got, err := sut(WithCaller(t.Context(), want))
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("Caller mismatch (-want +got):\n%s", diff)
	}
}

func TestCallerAmbient_missingCallerReturnsUnauthenticated(t *testing.T) {
	sut := setUpCallerAmbient(t)

	if _, err := sut(t.Context()); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("got err %v, want ErrUnauthenticated", err)
	}
}

func TestCallerAmbient_emptySubjectReturnsUnauthenticated(t *testing.T) {
	sut := setUpCallerAmbient(t)
	ctx := WithCaller(t.Context(), domain.Caller{Team: "release"})

	if _, err := sut(ctx); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("got err %v, want ErrUnauthenticated", err)
	}
}
