package scope

import (
	"context"
	"reflect"

	"github.com/dustinheestand/godi/source"
)

// Map fans out src concurrently across items, entering a fresh cache for each
// item's concrete child scope type on ctx, and returns results in input order.
//
// Any parent scope caches already entered on ctx remain intact and shared
// across all items, while each item gets an isolated child cache. The first
// non-nil error cancels sibling items and is returned.
func Map[In any, Child Scope, Out any](
	ctx context.Context,
	items []In,
	buildScope func(In) Child,
	src source.Source[Child, Out],
) ([]Out, error) {
	if len(items) == 0 {
		return nil, nil
	}
	out := make([]Out, len(items))
	g := source.NewGroup(ctx)
	for i, item := range items {
		child := buildScope(item)
		childType := reflect.TypeOf(child)
		source.FetchFunc(g, func(gctx context.Context) (Out, error) {
			if childType != nil {
				gctx = enterType(gctx, childType)
			}
			return src(gctx, child)
		}, &out[i])
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return out, nil
}
