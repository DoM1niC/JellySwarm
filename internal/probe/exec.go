package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/rescue"
)

const (
	probeTimeout   = 5 * time.Minute  // auch langsame Netzlaufwerke
	extractTimeout = 30 * time.Minute // wie SubtitleEncoder/AttachmentExtractor
	maxProbeOutput = 32 << 20
	maxStderr      = 64 << 10
)

// ErrOutputLimit: Der Prozess hat mehr ausgegeben als erlaubt und wurde beendet.
var ErrOutputLimit = errors.New("Ausgabe zu groß")

// ExitError ist ein Prozess, der mit einem Fehler endete.
type ExitError struct {
	Tool   string
	Code   int // -1 bei Abbruch durch ein Signal
	Stderr string
}

func (e *ExitError) Error() string {
	msg := fmt.Sprintf("%s endete mit Code %d", e.Tool, e.Code)
	if t := lastLines(e.Stderr, 3); t != "" {
		msg += ": " + t
	}
	return msg
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(strings.Join(l[max(0, len(l)-n):], " | "))
}

// tail behält nur das Ende der Ausgabe.
type tail struct {
	buf []byte
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2*t.max {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-t.max:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	return strings.ToValidUTF8(string(t.buf[max(0, len(t.buf)-t.max):]), "\ufffd")
}

// limited bricht ab, sobald die Grenze überschritten ist. Der Puffer ist bewusst nicht eingebettet: Mit seinem ReadFrom würde io.Copy
// an Write und damit an der Grenze vorbeischreiben.
type limited struct {
	buf  bytes.Buffer
	max  int64
	stop func()
	over bool
}

func (l *limited) Write(p []byte) (int, error) {
	if int64(l.buf.Len()+len(p)) > l.max {
		l.over = true
		l.stop()
		return 0, ErrOutputLimit
	}
	return l.buf.Write(p)
}

type command struct {
	tool    string // Pfad
	args    []string
	dir     string
	stdin   io.Reader
	stdout  func(io.Reader) error // sonst landet die Ausgabe in output.stdout
	timeout time.Duration
	maxOut  int64
	quiet   bool // läuft mit niedriger Priorität
}

type output struct {
	stdout []byte
	stderr string
}

// run startet einen Prozess ohne Shell, wartet auf ihn und beendet bei Abbruch die ganze Prozessgruppe.
func run(ctx context.Context, log *slog.Logger, c command) (output, error) {
	if c.tool == "" {
		return output{}, errors.New("Pfad zu ffmpeg/ffprobe fehlt")
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.tool, c.args...)
	cmd.Dir = c.dir
	cmd.Stdin = c.stdin
	cmd.WaitDelay = 5 * time.Second
	prepare(cmd)
	stderr := &tail{max: maxStderr}
	cmd.Stderr = stderr
	stdout := &limited{max: c.maxOut, stop: cancel}
	var pipe io.ReadCloser
	if c.stdout == nil {
		cmd.Stdout = stdout
	} else {
		var err error
		if pipe, err = cmd.StdoutPipe(); err != nil {
			return output{}, err
		}
	}
	log.Debug("Prozess startet", "programm", c.tool, "argumente", redact(c.args))
	if err := cmd.Start(); err != nil {
		return output{}, fmt.Errorf("%s startet nicht: %w", toolName(c.tool), err)
	}
	if c.quiet {
		lowerPriority(cmd.Process.Pid)
	}
	var readErr error
	if pipe != nil {
		if readErr = c.stdout(pipe); readErr != nil {
			cancel()
		}
		_, _ = io.Copy(io.Discard, pipe)
	}
	err := cmd.Wait()
	out := output{stdout: stdout.buf.Bytes(), stderr: stderr.String()}
	switch {
	case readErr != nil:
		return out, readErr
	case stdout.over:
		return out, fmt.Errorf("%s: %w", toolName(c.tool), ErrOutputLimit)
	case ctx.Err() != nil:
		return out, fmt.Errorf("%s abgebrochen: %w", toolName(c.tool), ctx.Err())
	case err == nil:
		return out, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out, &ExitError{Tool: toolName(c.tool), Code: exit.ExitCode(), Stderr: out.stderr}
	}
	return out, fmt.Errorf("%s: %w", toolName(c.tool), err)
}

// OwnGroup startet einen Prozess in einer eigenen Gruppe; ein Abbruch beendet dann auch alles, was er selbst gestartet hat.
func OwnGroup(cmd *exec.Cmd) { prepare(cmd) }

// redact entfernt Zugangsdaten und Abfrageteile aus Adressen, bevor sie ins Log gehen.
func redact(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if scheme, rest, ok := strings.Cut(a, "://"); ok {
			rest, _, _ = strings.Cut(rest, "?")
			if j := strings.LastIndexByte(leftPart(rest, '/'), '@'); j >= 0 {
				rest = rest[j+1:]
			}
			a = scheme + "://" + rest
		} else if i > 0 && args[i-1] == "-headers" {
			a = "…"
		}
		out[i] = a
	}
	return out
}

func toolName(path string) string {
	return path[strings.LastIndexAny(path, `/\`)+1:]
}

// once fasst gleichzeitige Aufrufe mit demselben Schlüssel zusammen. Die Arbeit hängt nicht am Abbruch des ersten Aufrufers,
// sonst verlören die übrigen ihr Ergebnis; sie ist durch die Zeitlimits der Prozesse begrenzt.
func (s *Service) once(ctx context.Context, key string, work func(context.Context) (any, error)) (any, error) {
	ch := s.flight.DoChan(key, func() (_ any, err error) {
		defer rescue.Error(s.log, "Auslesen", &err) // singleflight beendete sonst den Server
		inner, cancel := context.WithCancel(context.WithoutCancel(ctx))
		defer cancel()
		defer context.AfterFunc(s.base, cancel)()
		return work(inner)
	})
	select {
	case r := <-ch:
		return r.Val, r.Err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
