package goagent

import (
	"context"
	"iter"
)

// Messages adapts an SDK channel without waiting forever for an uncooperative
// provider to close it. Callers still own native shutdown and terminal validation.
func Messages[T any](ctx context.Context, messages <-chan T) iter.Seq[T] {
	return func(yield func(T) bool) {
		if ctx == nil {
			ctx = context.Background()
		}
		for {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-messages:
				if !ok || !yield(msg) {
					return
				}
			}
		}
	}
}
