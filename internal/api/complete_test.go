package api

import (
	"slices"
	"testing"
)

// Jede Operation des Originals hat einen Handler oder steht hier mit Grund.
func TestOperations(t *testing.T) {
	t.Parallel()
	s := fedStart(t, false)
	var missing []string
	for _, r := range contract {
		if s.ops[getOp(r.Operation)] == nil && s.ops[r.Operation] == nil && !slices.Contains(missing, r.Operation) {
			missing = append(missing, r.Operation)
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		t.Errorf("%d ohne Handler: %q", len(missing), missing)
	}
	for _, r := range legacy {
		if s.ops[r.Operation] == nil {
			t.Errorf("%s %s ohne Handler", r.Method, r.Path)
		}
	}
}
