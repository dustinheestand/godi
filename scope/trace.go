package scope

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Event describes a single evaluation (compute, coalesced singleflight join,
// or memoized cache hit) of a memoized source.Source node.
type Event struct {
	Node      string
	Scope     string
	Hit       bool // true for both finished cache hits and coalesced singleflight joins
	Coalesced bool // true specifically when this caller joined an in-flight computation
	Duration  time.Duration
	Err       error
}

// Tracer observes memoized data-graph node evaluations.
type Tracer interface {
	Record(Event)
}

type tracerKey struct{}

// WithTracer attaches a Tracer to ctx so all memoized source.Source nodes
// report execution counts, cache hits, coalescing, and timings automatically.
func WithTracer(ctx context.Context, t Tracer) context.Context {
	return context.WithValue(ctx, tracerKey{}, t)
}

func tracerFromContext(ctx context.Context) Tracer {
	t, _ := ctx.Value(tracerKey{}).(Tracer)
	return t
}

// Recorder is a thread-safe in-memory Tracer useful for tests and diagnostics.
type Recorder struct {
	mu     sync.Mutex
	events []Event
}

// NewRecorder returns an empty Recorder.
func NewRecorder() *Recorder {
	return &Recorder{}
}

// Record appends e to the recorder.
func (r *Recorder) Record(e Event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

// Events returns a snapshot copy of all recorded events.
func (r *Recorder) Events() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

// NodeStats aggregates counts per (Scope, Node) pair.
type NodeStats struct {
	Scope     string
	Node      string
	Computes  int
	CacheHits int
	Coalesced int
	Errors    int
}

// Stats aggregates all recorded events grouped by (Scope, Node).
func (r *Recorder) Stats() []NodeStats {
	type key struct{ scope, node string }
	byKey := make(map[key]*NodeStats)

	for _, e := range r.Events() {
		k := key{scope: e.Scope, node: e.Node}
		st, ok := byKey[k]
		if !ok {
			st = &NodeStats{Scope: e.Scope, Node: e.Node}
			byKey[k] = st
		}
		if e.Hit {
			st.CacheHits++
			if e.Coalesced {
				st.Coalesced++
			}
		} else {
			st.Computes++
		}
		if e.Err != nil {
			st.Errors++
		}
	}

	out := make([]NodeStats, 0, len(byKey))
	for _, st := range byKey {
		out = append(out, *st)
	}
	slices.SortFunc(out, func(a, b NodeStats) int {
		return cmp.Or(cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.Node, b.Node))
	})
	return out
}

// FormatSummary renders a compact table of computes vs cache hits for debugging/demos.
func (r *Recorder) FormatSummary() string {
	stats := r.Stats()
	nodeW, scopeW := len("NODE"), len("SCOPE")
	for _, st := range stats {
		nodeW = max(nodeW, len(st.Node))
		scopeW = max(scopeW, len(st.Scope))
	}
	nodeW += 2
	scopeW += 2
	totalW := nodeW + scopeW + 28

	var b strings.Builder
	fmt.Fprintf(&b, "%-*s %-*s %8s %8s %9s\n", nodeW, "NODE", scopeW, "SCOPE", "COMPUTES", "HITS", "COALESCED")
	fmt.Fprintf(&b, "%s\n", strings.Repeat("-", totalW))
	for _, st := range stats {
		fmt.Fprintf(&b, "%-*s %-*s %8d %8d %9d\n", nodeW, st.Node, scopeW, st.Scope, st.Computes, st.CacheHits, st.Coalesced)
	}
	return b.String()
}
