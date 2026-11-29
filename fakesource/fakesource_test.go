package fakesource_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dustinheestand/godi/fakesource"
)

type sampleReq struct {
	Name string
	Tags []string
}

type sampleScope struct {
	Req   *sampleReq
	token string
}

func (sampleScope) ThisIsAScope() {}

type spyTB struct {
	testing.TB
	errors []string
}

func (s *spyTB) Helper() {}
func (s *spyTB) Errorf(format string, args ...any) {
	s.errors = append(s.errors, format)
}

func TestProducingLateBinding(t *testing.T) {
	req := sampleScope{
		Req:   &sampleReq{Name: "release-1", Tags: []string{"a", "b"}},
		token: "opaque",
	}

	var (
		bar    int
		barErr error
	)
	src := fakesource.Producing(t, req, &bar, &barErr)

	bar = 9
	got, err := src(context.Background(), req)
	if err != nil || got != 9 {
		t.Fatalf("got (%d, %v), want (9, nil)", got, err)
	}

	sentinel := errors.New("upstream failed")
	barErr = sentinel
	_, err = src(context.Background(), req)
	if !errors.Is(err, sentinel) {
		t.Fatalf("got err %v, want %v", err, sentinel)
	}
}

func TestAmbientLateBinding(t *testing.T) {
	var (
		caller    string
		callerErr error
	)
	amb := fakesource.Ambient(t, &caller, &callerErr)

	caller = "releng-bot"
	got, err := amb(context.Background())
	if err != nil || got != "releng-bot" {
		t.Fatalf("got (%q, %v), want (releng-bot, nil)", got, err)
	}

	sentinel := errors.New("unauthenticated")
	callerErr = sentinel
	_, err = amb(context.Background())
	if !errors.Is(err, sentinel) {
		t.Fatalf("got err %v, want %v", err, sentinel)
	}
}

func TestProducingDetectsInPlaceMutation(t *testing.T) {
	spy := &spyTB{TB: t}
	req := sampleScope{
		Req:   &sampleReq{Name: "release-1", Tags: []string{"a", "b"}},
		token: "opaque",
	}
	var out string
	src := fakesource.Producing(spy, req, &out, nil)

	req.Req.Tags[1] = "mutated"
	_, _ = src(context.Background(), req)

	if len(spy.errors) == 0 {
		t.Fatal("expected fakesource.Producing to flag in-place scope mutation, got no errors")
	}
	if !strings.Contains(spy.errors[0], "mutated or mismatched") {
		t.Fatalf("unexpected error message: %q", spy.errors[0])
	}
}

func TestProducingDetectsDifferentScopeToken(t *testing.T) {
	spy := &spyTB{TB: t}
	req1 := sampleScope{Req: &sampleReq{Name: "one"}, token: "t1"}
	req2 := sampleScope{Req: &sampleReq{Name: "one"}, token: "t2"}

	var out string
	src := fakesource.Producing(spy, req1, &out, nil)
	_, _ = src(context.Background(), req2)

	if len(spy.errors) == 0 {
		t.Fatal("expected fakesource.Producing to flag different unexported scope field")
	}
}
