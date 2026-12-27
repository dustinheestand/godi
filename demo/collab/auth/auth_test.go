package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/source"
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

func TestHTTPMiddleware_attachesCallerFromHeaders(t *testing.T) {
	sut := setUpCallerAmbient(t)
	var (
		got    domain.Caller
		gotErr error
	)
	h := HTTPMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got, gotErr = sut(r.Context())
	}))

	req := httptest.NewRequest(http.MethodPost, "/v1/dry-run", nil)
	req.Header.Set(HeaderCallerSubject, " releng-bot ")
	req.Header.Set(HeaderCallerTeam, " release ")
	req.Header.Set(HeaderCallerBot, "TRUE")

	h.ServeHTTP(httptest.NewRecorder(), req)
	if gotErr != nil {
		t.Fatalf("sut: %v", gotErr)
	}
	want := domain.Caller{Subject: "releng-bot", Team: "release", IsBot: true}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("Caller mismatch (-want +got):\n%s", diff)
	}
}

func TestHTTPMiddleware_omitsCallerWhenSubjectHeaderMissing(t *testing.T) {
	sut := setUpCallerAmbient(t)
	var gotErr error
	h := HTTPMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, gotErr = sut(r.Context())
	}))

	req := httptest.NewRequest(http.MethodPost, "/v1/dry-run", nil)
	req.Header.Set(HeaderCallerTeam, "release")

	h.ServeHTTP(httptest.NewRecorder(), req)
	if !errors.Is(gotErr, ErrUnauthenticated) {
		t.Fatalf("got err %v, want ErrUnauthenticated", gotErr)
	}
}
