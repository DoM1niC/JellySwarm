package probe

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

const loudnessTimeout = 6 * time.Hour // ganze Alben und Hörbücher

var integratedLoudness = regexp.MustCompile(`(?m)^\s+I:\s+(\S+)\s+LUFS`)

// Loudness misst die Lautheit nach EBU R128 in LUFS. Mehrere Dateien zählen wie ein Album als ein Stück.
func (s *Service) Loudness(ctx context.Context, paths ...string) (float64, error) {
	if len(paths) == 0 {
		return 0, errors.New("Pfad fehlt")
	}
	for _, p := range paths {
		if PathProtocol(p) != dto.MediaProtocolFile || strings.ContainsAny(p, "\r\n\x00") {
			return 0, fmt.Errorf("%w: Lautheit nur von Dateien", ErrUnsupported)
		}
	}
	input := []string{"-i", "file:" + paths[0]}
	if len(paths) > 1 {
		dir, err := s.tempDir("album-*")
		if err != nil {
			return 0, err
		}
		defer os.RemoveAll(dir)
		var b strings.Builder
		for _, p := range paths {
			fmt.Fprintf(&b, "file 'file:%s'\n", strings.ReplaceAll(p, "'", `'\''`))
		}
		list := filepath.Join(dir, "liste.concat")
		if err := os.WriteFile(list, []byte(b.String()), 0o600); err != nil {
			return 0, err
		}
		input = []string{"-f", "concat", "-safe", "0", "-i", list}
	}
	if err := s.heavy.Acquire(ctx, 1); err != nil {
		return 0, err
	}
	defer s.heavy.Release(1)
	args := append([]string{"-hide_banner", "-nostdin"}, input...)
	out, err := run(ctx, s.log, command{
		tool: s.cfg.FFmpegPath, args: append(args, "-map", "0:a:0", "-af", "ebur128=framelog=verbose", "-f", "null", "-"),
		timeout: loudnessTimeout, maxOut: maxStderr, quiet: true,
	})
	if err != nil {
		return 0, err
	}
	m := integratedLoudness.FindAllStringSubmatch(out.stderr, -1)
	if len(m) == 0 {
		return 0, fmt.Errorf("%w: ffmpeg nennt keine Lautheit", ErrNotFound)
	}
	v, err := strconv.ParseFloat(m[len(m)-1][1], 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%w: unbrauchbare Lautheit %q", ErrNotFound, m[len(m)-1][1])
	}
	return v, nil
}
