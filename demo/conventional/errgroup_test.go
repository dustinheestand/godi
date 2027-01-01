package conventional

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

func TestErrGroup_runsAllTasksToCompletion(t *testing.T) {
	var completed atomic.Int32
	g := newErrGroup(context.Background())
	for range 5 {
		g.Go(func(context.Context) error {
			completed.Add(1)
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatalf("Wait() = %v, want nil", err)
	}
	if got := completed.Load(); got != 5 {
		t.Fatalf("completed = %d, want 5", got)
	}
}

func TestErrGroup_cancelsSiblingsOnFirstError(t *testing.T) {
	boom := errors.New("boom")
	started := make(chan struct{})
	siblingCanceled := make(chan struct{})

	g := newErrGroup(context.Background())
	g.Go(func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		close(siblingCanceled)
		return ctx.Err()
	})
	g.Go(func(context.Context) error {
		<-started
		return boom
	})

	err := g.Wait()
	if !errors.Is(err, boom) {
		t.Fatalf("Wait() = %v, want %v", err, boom)
	}
	select {
	case <-siblingCanceled:
	default:
		t.Fatal("expected sibling goroutine context to be canceled")
	}
}

func TestErrGroup_propagatesParentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	g := newErrGroup(ctx)
	g.Go(func(ctx context.Context) error {
		return ctx.Err()
	})
	if err := g.Wait(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait() = %v, want context.Canceled", err)
	}
}
