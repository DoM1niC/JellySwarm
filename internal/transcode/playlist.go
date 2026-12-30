package transcode

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

var errNoRuntime = errors.New("ohne Laufzeit oder Segmentlänge keine Playlist")

// computeSegments legt die Segmentgrenzen auf die Schlüsselbilder; Längen in Ticks.
func computeSegments(keyframes []int64, total int64, desiredMs int) []int64 {
	if n := len(keyframes); n > 0 {
		total = max(total, keyframes[n-1])
	}
	step := int64(desiredMs) * dto.TicksPerMillisecond
	cut, last := step, int64(0)
	var out []int64
	for _, k := range keyframes {
		if k >= cut {
			out = append(out, k-last)
			last = k
			cut += step
		}
	}
	if total > last {
		out = append(out, total-last)
	}
	return out
}

// equalSegments teilt die Laufzeit gleichmäßig; Längen in Ticks.
func equalSegments(desiredMs int, total int64) ([]int64, error) {
	if desiredMs <= 0 || total <= 0 {
		return nil, errNoRuntime
	}
	step := int64(desiredMs) * dto.TicksPerMillisecond
	out := make([]int64, 0, total/step+1)
	for ; total >= step; total -= step {
		out = append(out, step)
	}
	if total > 0 {
		out = append(out, total)
	}
	return out, nil
}

// extractionAllowed ist IsExtractionAllowedForFile.
func extractionAllowed(path string, allowed []string) bool {
	ext := strings.TrimPrefix(filepath.Ext(path), ".")
	if ext == "" {
		return false
	}
	for _, a := range allowed {
		if eq(ext, strings.TrimLeft(a, ".")) {
			return true
		}
	}
	return false
}

func seconds(ticks int64) float64 { return float64(ticks) / float64(dto.TicksPerSecond) }

// writeMainPlaylist ist der zweite Teil von CreateMainPlaylist. query beginnt mit „?“.
func writeMainPlaylist(out io.Writer, segments []int64, desiredMs int, container, query string) error {
	w := bufio.NewWriter(out)
	ext := segmentExt(container)
	fmp4 := eq(ext, ".mp4")
	version := 3
	if fmp4 {
		version = 7
	}
	longest := int64(0)
	for _, s := range segments {
		longest = max(longest, s)
	}
	target := math.Ceil(seconds(longest))
	if len(segments) == 0 {
		target = float64(desiredMs)
	}
	fmt.Fprintf(w, "#EXTM3U\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-VERSION:%d\n#EXT-X-TARGETDURATION:%s\n#EXT-X-MEDIA-SEQUENCE:0\n",
		version, f64(target))
	if fmp4 {
		fmt.Fprintf(w, "#EXT-X-MAP:URI=\"hls1/main/-1%s%s&runtimeTicks=0&actualSegmentLengthTicks=0\"\n", ext, query)
	}
	pos := int64(0)
	for i, l := range segments {
		fmt.Fprintf(w, "#EXTINF:%.6f, nodesc\nhls1/main/%d%s%s&runtimeTicks=%d&actualSegmentLengthTicks=%d\n",
			seconds(l), i, ext, query, pos, l)
		pos += l
	}
	fmt.Fprint(w, "#EXT-X-ENDLIST\n")
	return w.Flush()
}

// liveText ist GetLivePlaylistText: der Pfad der Init-Datei bekommt dieselbe Vorsilbe wie die Segmente.
func liveText(text, playlist, container string) string {
	if !eq(segmentExt(container), ".mp4") {
		return text
	}
	name := filepath.Base(trimExt(playlist))
	init := name + "-1" + segmentExt(container)
	return strings.ReplaceAll(text, `"`+init+`"`, `"hls/`+name+"/"+init+`"`)
}

// Codec-Angaben für CODECS (HlsCodecStringHelpers)

func aacString(profile string) string {
	if eq(profile, "HE-AAC") {
		return "mp4a.40.5"
	}
	return "mp4a.40.2"
}

func dtsString(profile string) string {
	switch {
	case eqAny(profile, "DTS-HD HRA", "DTS-HD MA", "DTS-HD MA + DTS:X", "DTS-HD MA + DTS:X IMAX"):
		return "dtsh"
	case eq(profile, "DTS Express"):
		return "dtse"
	}
	return "dtsc"
}

func h264String(profile string, level int) string {
	p := "4240"
	switch strings.ToLower(profile) {
	case "high":
		p = "6400"
	case "main":
		p = "4D40"
	case "baseline":
		p = "42E0"
	}
	return fmt.Sprintf("avc1.%s%02X", p, level)
}

func h265String(profile string, level int) string {
	p := "1.4"
	if eqAny(profile, "main10", "main 10") {
		p = "2.4"
	}
	return fmt.Sprintf("hvc1.%s.L%d.B0", p, level)
}

func normalDepth(d int) int {
	if d != 10 && d != 12 {
		return 8
	}
	return d
}

func vp9String(width, height int, pixelFormat string, framerate float64, depth int) string {
	p := "00"
	switch pixelFormat {
	case "yuv422p", "yuv444p":
		p = "01"
	case "yuv420p10le", "yuv420p12le":
		p = "02"
	case "yuv422p10le", "yuv422p12le", "yuv444p10le", "yuv444p12le":
		p = "03"
	}
	size := width * height
	rate := float64(size) * framerate
	pick := func(limits []float64, levels ...string) string {
		for i, l := range limits {
			if rate <= l {
				return levels[i]
			}
		}
		return levels[len(limits)]
	}
	level := "00"
	switch {
	case size <= 0:
	case size <= 36864:
		level = "10"
	case size <= 73728:
		level = "11"
	case size <= 122880:
		level = "20"
	case size <= 245760:
		level = "21"
	case size <= 552960:
		level = "30"
	case size <= 983040:
		level = "31"
	case size <= 2228224:
		level = pick([]float64{83558400}, "40", "41")
	case size <= 8912896:
		level = pick([]float64{311951360, 588251136}, "50", "51", "52")
	case size <= 35651584:
		level = pick([]float64{1176502272, 4706009088}, "60", "61", "62")
	}
	return fmt.Sprintf("vp09.%s.%s.%02d", p, level, normalDepth(depth))
}

func av1String(profile string, level, depth int) string {
	p := 0
	switch strings.ToLower(profile) {
	case "high":
		p = 1
	case "professional":
		p = 2
	}
	if level <= 0 || level > 31 {
		level = 19 // 6.3
	}
	return fmt.Sprintf("av01.%d.%02dM.%02d", p, level, normalDepth(depth))
}

func doviString(profile, level int, codec string) string {
	tag := "dvh1"
	if eq(codec, "av1") {
		tag = "dav1"
	}
	return fmt.Sprintf("%s.%02d.%02d", tag, profile, level)
}
