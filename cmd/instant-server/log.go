package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	logSize  = 100_000_000 // wie die Vorgabe des Originals
	logFiles = 3
)

// logs schreibt auf die Konsole und in log_JJJJMMTT.log; wird eine Datei zu groß, geht es in log_JJJJMMTT_001.log weiter.
type logs struct {
	mu   sync.Mutex
	dir  string
	f    *os.File
	day  string
	size int64
	n    int
	out  io.Writer
}

func newLog(dir string) *logs { return &logs{dir: dir, out: os.Stdout} }

func (l *logs) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
}

func (l *logs) write(at time.Time, console, file []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = l.out.Write(console)
	if day := at.Format("20060102"); l.f == nil || day != l.day || l.size+int64(len(file)) > logSize {
		if day != l.day {
			l.n = 0
		} else if l.f != nil {
			l.n++
		}
		l.day = day
		l.next()
	}
	if l.f != nil {
		n, _ := l.f.Write(file)
		l.size += int64(n)
	}
}

func (l *logs) next() {
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
	for ; l.n < 1000; l.n++ {
		name := "log_" + l.day
		if l.n > 0 {
			name += fmt.Sprintf("_%03d", l.n)
		}
		f, err := os.OpenFile(filepath.Join(l.dir, name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return // die Konsole bleibt
		}
		if i, err := f.Stat(); err == nil && i.Size() < logSize {
			l.f, l.size = f, i.Size()
			break
		}
		f.Close()
	}
	old, _ := filepath.Glob(filepath.Join(l.dir, "log_[0-9]*.log"))
	slices.Sort(old)
	for len(old) > logFiles {
		os.Remove(old[0])
		old = old[1:]
	}
}

// handler schreibt Zeilen in der Form des Originals, damit Auswertungen weiter funktionieren: [Zeit] [INF] [0] Quelle: Text.
type handler struct {
	out    *logs
	level  slog.Level
	prefix string // Gruppen
	attrs  []byte
}

func (h *handler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level }

func (h *handler) WithGroup(name string) slog.Handler {
	c := *h
	c.prefix += name + "."
	return &c
}

func (h *handler) WithAttrs(l []slog.Attr) slog.Handler {
	c := *h
	b := bytes.NewBuffer(slices.Clone(h.attrs))
	for _, a := range l {
		attr(b, h.prefix, a)
	}
	c.attrs = b.Bytes()
	return &c
}

func (h *handler) Handle(_ context.Context, r slog.Record) error {
	level := "INF"
	switch {
	case r.Level < slog.LevelInfo:
		level = "DBG"
	case r.Level >= slog.LevelError:
		level = "ERR"
	case r.Level >= slog.LevelWarn:
		level = "WRN"
	}
	var b bytes.Buffer
	b.WriteString(line(r.Message))
	b.Write(h.attrs)
	r.Attrs(func(a slog.Attr) bool { attr(&b, h.prefix, a); return true })
	b.WriteByte('\n')
	tail := "] [" + level + "] [0] Instant: " + b.String()
	h.out.write(r.Time, []byte("["+r.Time.Format("15:04:05.000")+tail), []byte("["+r.Time.Format("2006-01-02 15:04:05.000 -07:00")+tail))
	return nil
}

func attr(b *bytes.Buffer, prefix string, a slog.Attr) {
	v := a.Value.Resolve()
	if v.Kind() == slog.KindGroup {
		for _, x := range v.Group() {
			attr(b, prefix+a.Key+".", x)
		}
		return
	}
	if a.Key == "" {
		return
	}
	t := v.String()
	if t == "" || strings.ContainsAny(t, " \"=\t") {
		t = strconv.Quote(t)
	}
	b.WriteString(" " + prefix + a.Key + "=" + line(t))
}

// line hält einen Eintrag auf einer Zeile: Fremde Texte dürfen keine Zeilen vortäuschen.
func line(t string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' && r != '\t' || r == 0x7f {
			return ' '
		}
		return r
	}, t)
}
