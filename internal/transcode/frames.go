package transcode

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// FrameArguments sind die ffmpeg-Argumente für Einzelbilder in festem Abstand.
type FrameArguments struct {
	Input   []string // alles bis einschließlich -i und -map
	Filter  string   // Wert für -vf
	Encoder string
}

// FrameArguments baut die Argumente für Vorschaubilder mit der eingestellten Hardware (ExtractVideoImagesOnIntervalAccelerated); nil = Software.
func (s *Service) FrameArguments(src *dto.MediaSourceInfo, v *dto.MediaStream, width int, interval time.Duration, keyframesOnly, encode bool) (*FrameArguments, error) {
	return NewEncodingHelper(s.d.Caps, s.d.Options()).frames(src, v, width, interval, keyframesOnly, encode)
}

func (h *EncodingHelper) frames(src *dto.MediaSourceInfo, v *dto.MediaStream, width int, interval time.Duration, keyframesOnly, encode bool) (*FrameArguments, error) {
	hw := h.o.HardwareAccelerationType
	if hw == hwNone || hw == "" || interval <= 0 {
		return nil, nil
	}
	if keyframesOnly {
		// nicht jeder Hardware-Dekoder kann nur Schlüsselbilder lesen
		switch {
		case hw == hwNvenc && h.o.EnableEnhancedNvdecDecoder, hw == hwAmf && h.windows(), hw == hwQsv && h.o.PreferSystemNativeHwDecoder,
			hw == hwVaapi, hw == hwVideotoolbox, hw == hwRkmpp:
		default:
			return nil, nil
		}
	}
	index := findIndex(src.MediaStreams, v)
	if index < 0 {
		return nil, errors.New("transcode: Bildspur gehört nicht zur Quelle")
	}
	k := *v
	k.Height = displayHeight(v)
	rate := float64(float32(1 / interval.Seconds()))
	st := &State{Req: &Request{MaxWidth: &width, MaxFramerate: &rate}, Type: Progressive, IsVideoRequest: true, MediaSource: src, VideoStream: &k,
		VideoType: dto.VideoTypeVideoFile, InputProtocol: dto.MediaProtocolFile, MediaPath: src.Path, OutputVideoCodec: "mjpeg"}
	enc := "mjpeg"
	if encode {
		enc = h.videoEncoder(st)
	}
	filter, n := "", -1
	if a := SplitArgs(h.videoFilters(st, enc)); len(a) == 2 && a[0] == "-vf" {
		filter, n = a[1], strings.Index(a[1], "fps=")
	}
	if n < 0 {
		return nil, nil // Bildrate unbekannt; der Weg in Software begrenzt sie immer
	}
	if !keyframesOnly {
		// ungültige Zeitstempel aus dem Container durch laufende ersetzen
		in := 30.0
		if r := refFrameRate(v); r != nil && *r > 0 {
			in = *r
		}
		filter = filter[:n] + "setpts=N/" + strconv.FormatFloat(in, 'f', 3, 64) + "/TB," + filter[n:]
	}
	return &FrameArguments{Input: append(SplitArgs(h.inputArgument(st)), "-map", "0:"+strconv.Itoa(index)), Filter: filter, Encoder: enc}, nil
}

// displayHeight rechnet die Höhe gestreckt gespeicherter Bilder um: Hardware skaliert auf feste Maße und kennt kein Seitenverhältnis der Bildpunkte.
func displayHeight(v *dto.MediaStream) *int {
	a, b, _ := strings.Cut(v.AspectRatio, ":")
	wa, err1 := strconv.ParseFloat(a, 64)
	ha, err2 := strconv.ParseFloat(b, 64)
	if err1 != nil || err2 != nil || v.Width == nil || v.Height == nil || !(wa > 0 && ha > 0) || math.IsInf(ha/wa, 0) {
		return v.Height
	}
	w, h := float64(*v.Width), float64(*v.Height)
	if out := math.RoundToEven(w * ha / wa); math.Abs(w*ha-h*wa) > .05 && out >= 1 && out <= 1<<16 {
		return dto.P(int(out))
	}
	return v.Height
}
