package remote

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
)

// Ein Absturz in einem Teil bricht den Abgleich mit einem Fehler ab, statt dass er als vollständig gilt.
func TestEachPanic(t *testing.T) {
	t.Parallel()
	var done atomic.Int32
	err := each(t.Context(), make([]int, 100), func(context.Context, int) error {
		if done.Add(1) == 3 {
			panic("oh")
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "oh") {
		t.Error(err)
	}
	if err := each(t.Context(), make([]int, 100), func(context.Context, int) error { return nil }); err != nil {
		t.Error(err)
	}
}
