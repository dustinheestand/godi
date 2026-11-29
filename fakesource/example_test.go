package fakesource_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/source"
)

type exampleScope struct{ id string }

func (exampleScope) ThisIsAScope() {}

type doubleModule struct {
	Input source.Source[exampleScope, int]
}

func (m doubleModule) produce(ctx context.Context, s exampleScope) (int, error) {
	n, err := m.Input(ctx, s)
	if err != nil {
		return 0, err
	}
	return n * 2, nil
}

type doubleController struct {
	input    int
	inputErr error
}

func setUpDouble(t testing.TB, req exampleScope) (doubleModule, *doubleController) {
	ctrl := &doubleController{}
	sut := doubleModule{
		Input: fakesource.Producing(t, req, &ctrl.input, &ctrl.inputErr),
	}
	return sut, ctrl
}

func ExampleProducing() {
	// In a real test, pass t from func TestDouble(t *testing.T).
	req := exampleScope{id: "opaque-token"}
	sut, ctrl := setUpDouble(&testing.T{}, req)
	ctrl.input = 9

	got, err := sut.produce(context.Background(), req)
	fmt.Printf("got=%d err=%v\n", got, err)
	// Output:
	// got=18 err=<nil>
}

func ExampleAmbient() {
	var (
		caller    string
		callerErr error
	)
	amb := fakesource.Ambient(&testing.T{}, &caller, &callerErr)
	caller = "release-bot"

	got, err := amb(context.Background())
	fmt.Printf("caller=%s err=%v\n", got, err)
	// Output:
	// caller=release-bot err=<nil>
}
