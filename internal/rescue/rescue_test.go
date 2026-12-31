package rescue

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestRescue(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	log := slog.New(slog.NewTextHandler(&b, nil))
	broken := func() { var m map[string]int; m["x"]++ }
	Do(log, "Eins", broken)
	if s := b.String(); !strings.Contains(s, "bei=Eins") || !strings.Contains(s, "nil map") || !strings.Contains(s, "rescue_test.go") {
		t.Error(s)
	}
	if err := Call(log, "Zwei", func() error { broken(); return nil }); err == nil || !strings.Contains(err.Error(), "Zwei") {
		t.Error(err)
	}
	b.Reset()
	want := errors.New("x")
	if err := Call(log, "Drei", func() error { return want }); err != want || b.Len() > 0 {
		t.Error(err, b.String())
	}
}
