package probe

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Keyframes sind die Schlüsselbilder der Bildspur (KeyframeData im Original).
type Keyframes struct {
	DurationTicks int64
	Ticks         []int64
}

const maxKeyframes = 5_000_000

// Keyframes liest die Schlüsselbilder: bei .mkv aus dem Index (schnell), sonst oder wenn der fehlt, mit ffprobe (liest die ganze Datei).
func (s *Service) Keyframes(ctx context.Context, path string) (Keyframes, error) {
	if hasSuffixFold(path, ".mkv") {
		k, err := MatroskaKeyframes(path)
		if err == nil && len(k.Ticks) > 0 {
			return k, nil
		}
		s.log.Info("Kein brauchbarer Matroska-Index, Schlüsselbilder kommen von ffprobe", "datei", path, "fehler", err)
	}
	return s.FFprobeKeyframes(ctx, path)
}

// FFprobeKeyframes liest die Schlüsselbilder der ersten Bildspur mit ffprobe.
func (s *Service) FFprobeKeyframes(ctx context.Context, path string) (Keyframes, error) {
	if PathProtocol(path) != dto.MediaProtocolFile {
		return Keyframes{}, fmt.Errorf("%w: Schlüsselbilder nur aus Dateien", ErrUnsupported)
	}
	v, err := s.once(ctx, "keyframes:"+path, func(ctx context.Context) (any, error) {
		if err := s.heavy.Acquire(ctx, 1); err != nil {
			return nil, err
		}
		defer s.heavy.Release(1)
		var k Keyframes
		_, err := run(ctx, s.log, command{
			tool: s.cfg.FFprobePath,
			// V statt v: Titelbilder zählen nicht als Bildspur.
			args: []string{"-fflags", "+genpts", "-v", "error", "-skip_frame", "nokey", "-show_entries", "format=duration",
				"-show_entries", "stream=duration", "-show_entries", "packet=pts_time,flags", "-select_streams", "V:0", "-of", "csv", "-i", "file:" + path},
			stdout:  func(r io.Reader) (err error) { k, err = parseKeyframes(r); return err },
			timeout: extractTimeout, quiet: true,
		})
		return k, err
	})
	k, _ := v.(Keyframes)
	if err == nil && len(k.Ticks) == 0 {
		err = fmt.Errorf("%w: keine Schlüsselbilder", ErrNotFound)
	}
	return k, err
}

func parseKeyframes(r io.Reader) (Keyframes, error) {
	var k Keyframes
	var stream, format float64
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		kind, rest, _ := strings.Cut(sc.Text(), ",")
		switch strings.ToLower(kind) {
		case "packet":
			pts, flags, _ := strings.Cut(rest, ",")
			if t, ok := decimalSeconds(pts); ok && strings.HasPrefix(flags, "K_") {
				if len(k.Ticks) >= maxKeyframes {
					return k, ErrOutputLimit
				}
				k.Ticks = append(k.Ticks, int64(math.RoundToEven(t*float64(dto.TicksPerSecond))))
			}
		case "stream":
			if t, ok := decimalSeconds(rest); ok {
				stream = t
			}
		case "format":
			if t, ok := decimalSeconds(rest); ok {
				format = t
			}
		}
	}
	// Die Dauer der Spur ist genauer als die des Containers.
	if stream <= 0 {
		stream = format
	}
	k.DurationTicks, _ = secondsToTicks(stream)
	return k, sc.Err()
}

func decimalSeconds(s string) (float64, bool) {
	if s == "" || strings.Trim(s, "0123456789.") != "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil && f < 1e9
}

// Elemente von Matroska, soweit sie hier zählen.
const (
	mkvSegment       = 0x18538067
	mkvSeekHead      = 0x114D9B74
	mkvSeek          = 0x4DBB
	mkvSeekID        = 0x53AB
	mkvSeekPosition  = 0x53AC
	mkvInfo          = 0x1549A966
	mkvTimestamp     = 0x2AD7B1
	mkvDuration      = 0x4489
	mkvTracks        = 0x1654AE6B
	mkvTrackEntry    = 0xAE
	mkvTrackNumber   = 0xD7
	mkvTrackType     = 0x83
	mkvCues          = 0x1C53BB6B
	mkvCuePoint      = 0xBB
	mkvCueTime       = 0xB3
	mkvCueTrack      = 0xB7
	mkvCueTrackNo    = 0xF7
	mkvCluster       = 0x1F43B675
	mkvUnknownSize   = -1
	maxMatroskaBlock = 64 << 20
)

var errMatroska = errors.New("Matroska-Struktur nicht lesbar")

// MatroskaKeyframes liest die Schlüsselbilder aus dem Index (Cues) einer .mkv-Datei.
func MatroskaKeyframes(path string) (Keyframes, error) {
	f, err := os.Open(path)
	if err != nil {
		return Keyframes{}, err
	}
	defer f.Close()
	return readMatroska(f)
}

func readMatroska(r io.ReaderAt) (Keyframes, error) {
	segment, err := findSegment(r)
	if err != nil {
		return Keyframes{}, err
	}
	at, err := matroskaPositions(r, segment)
	if err != nil {
		return Keyframes{}, err
	}
	block := func(id uint64) []byte {
		b, e := readElement(r, at[id], id)
		err = errors.Join(err, e)
		return b
	}
	info, tracks, cues := block(mkvInfo), block(mkvTracks), block(mkvCues)
	if err != nil {
		return Keyframes{}, err
	}
	scale, duration := uint64(1_000_000), 0.0
	eachElement(info, func(id uint64, b []byte) {
		switch id {
		case mkvTimestamp:
			scale = ebmlUint(b)
		case mkvDuration:
			duration = ebmlFloat(b)
		}
	})
	video := firstVideoTrack(tracks)
	if video == 0 || scale == 0 || scale > 1e12 {
		return Keyframes{}, fmt.Errorf("%w: keine Bildspur", errMatroska)
	}
	var k Keyframes
	k.DurationTicks, _ = secondsToTicks(duration * float64(scale) / 1e9)
	eachElement(cues, func(id uint64, b []byte) {
		if id != mkvCuePoint {
			return
		}
		var time uint64
		match := false
		eachElement(b, func(id uint64, b []byte) {
			switch id {
			case mkvCueTime:
				time = ebmlUint(b)
			case mkvCueTrack:
				eachElement(b, func(id uint64, b []byte) { match = match || id == mkvCueTrackNo && ebmlUint(b) == video })
			}
		})
		if match && time < math.MaxInt64/scale {
			k.Ticks = append(k.Ticks, int64(time*scale/100))
		}
	})
	return k, nil
}

func firstVideoTrack(tracks []byte) (number uint64) {
	eachElement(tracks, func(id uint64, b []byte) {
		if id != mkvTrackEntry || number != 0 {
			return
		}
		var no, kind uint64
		eachElement(b, func(id uint64, b []byte) {
			switch id {
			case mkvTrackNumber:
				no = ebmlUint(b)
			case mkvTrackType:
				kind = ebmlUint(b)
			}
		})
		if kind == 1 {
			number = no
		}
	})
	return number
}

func findSegment(r io.ReaderAt) (int64, error) {
	pos := int64(0)
	for range 16 {
		id, size, head, err := elementAt(r, pos)
		if err != nil {
			return 0, err
		}
		if id == mkvSegment {
			return pos + head, nil
		}
		if size == mkvUnknownSize {
			break
		}
		pos += head + size
	}
	return 0, fmt.Errorf("%w: kein Segment", errMatroska)
}

// matroskaPositions sucht Info, Tracks und Cues über das Verzeichnis am Anfang; ein Verweis auf ein weiteres Verzeichnis wird verfolgt.
func matroskaPositions(r io.ReaderAt, segment int64) (map[uint64]int64, error) {
	at := map[uint64]int64{}
	complete := func() bool { return at[mkvInfo] > 0 && at[mkvTracks] > 0 && at[mkvCues] > 0 }
	note := func(id uint64, pos int64) {
		if at[id] == 0 && pos >= segment {
			at[id] = pos
		}
	}
	seen := map[int64]bool{}
	var directory func(pos int64) error
	directory = func(pos int64) error {
		if seen[pos] || len(seen) > 4 {
			return nil
		}
		seen[pos] = true
		b, err := readElement(r, pos, mkvSeekHead)
		if err != nil {
			return err
		}
		var next []int64
		eachElement(b, func(id uint64, b []byte) {
			if id != mkvSeek {
				return
			}
			var target uint64
			offset := int64(-1)
			eachElement(b, func(id uint64, b []byte) {
				switch id {
				case mkvSeekID:
					target = ebmlUint(b)
				case mkvSeekPosition:
					offset = int64(ebmlUint(b) & math.MaxInt64)
				}
			})
			if offset < 0 || offset > math.MaxInt64-segment {
				return
			}
			switch target {
			case mkvInfo, mkvTracks, mkvCues:
				note(target, segment+offset)
			case mkvSeekHead:
				next = append(next, segment+offset)
			}
		})
		for _, n := range next {
			if !complete() {
				err = errors.Join(err, directory(n))
			}
		}
		return err
	}
	pos := segment
	for range 64 {
		if complete() {
			return at, nil
		}
		id, size, head, err := elementAt(r, pos)
		if err != nil || id == mkvCluster || size == mkvUnknownSize {
			break
		}
		switch id {
		case mkvInfo, mkvTracks, mkvCues:
			note(id, pos)
		case mkvSeekHead:
			if err := directory(pos); err != nil {
				return nil, err
			}
		}
		pos += head + size
	}
	if !complete() {
		return nil, fmt.Errorf("%w: Verzeichnis nennt Info, Tracks oder Cues nicht", errMatroska)
	}
	return at, nil
}

// ebmlVint liest eine Zahl variabler Länge; mask entfernt das Längenbit (bei Größen, nicht bei Kennungen).
func ebmlVint(b []byte, mask bool) (value uint64, length int) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0
	}
	length = 1
	for bit := byte(0x80); b[0]&bit == 0; bit >>= 1 {
		length++
	}
	if len(b) < length {
		return 0, 0
	}
	value = uint64(b[0])
	if mask {
		value &= 0xFF >> length
	}
	unknown := mask && value == 0xFF>>length
	for _, c := range b[1:length] {
		value = value<<8 | uint64(c)
		unknown = unknown && c == 0xFF
	}
	if unknown {
		value = math.MaxUint64
	}
	return value, length
}

// elementAt liest Kennung und Größe eines Elements; head ist die Länge dieser Angaben.
func elementAt(r io.ReaderAt, pos int64) (id uint64, size, head int64, err error) {
	var buf [12]byte
	n, err := r.ReadAt(buf[:], pos)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, 0, 0, err
	}
	id, a := ebmlVint(buf[:n], false)
	if a == 0 || a > 4 {
		return 0, 0, 0, errMatroska
	}
	length, b := ebmlVint(buf[a:n], true)
	if b == 0 {
		return 0, 0, 0, errMatroska
	}
	head = int64(a + b)
	switch {
	case length == math.MaxUint64:
		size = mkvUnknownSize
	case length > uint64(math.MaxInt64-pos-head):
		return 0, 0, 0, errMatroska
	default:
		size = int64(length)
	}
	return id, size, head, nil
}

func readElement(r io.ReaderAt, pos int64, want uint64) ([]byte, error) {
	id, size, head, err := elementAt(r, pos)
	if err != nil {
		return nil, err
	}
	if id != want || size < 0 || size > maxMatroskaBlock {
		return nil, fmt.Errorf("%w: Element %#x an falscher Stelle", errMatroska, want)
	}
	b, err := io.ReadAll(io.NewSectionReader(r, pos+head, size))
	if err == nil && int64(len(b)) < size {
		err = io.ErrUnexpectedEOF
	}
	return b, err
}

// eachElement geht die Elemente eines eingelesenen Blocks durch und hört beim ersten kaputten auf.
func eachElement(b []byte, visit func(id uint64, body []byte)) {
	for len(b) > 0 {
		id, a := ebmlVint(b, false)
		if a == 0 {
			return
		}
		size, n := ebmlVint(b[a:], true)
		if n == 0 || size > uint64(len(b)-a-n) {
			return
		}
		body := b[a+n:]
		visit(id, body[:size])
		b = body[size:]
	}
}

func ebmlUint(b []byte) (v uint64) {
	for _, c := range b[:min(len(b), 8)] {
		v = v<<8 | uint64(c)
	}
	return v
}

func ebmlFloat(b []byte) float64 {
	switch len(b) {
	case 4:
		return float64(math.Float32frombits(binary.BigEndian.Uint32(b)))
	case 8:
		return math.Float64frombits(binary.BigEndian.Uint64(b))
	}
	return 0
}
