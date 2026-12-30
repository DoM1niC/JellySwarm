package probe

import (
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Texts sind die übersetzten Bestandteile der Spurtitel. Leere Felder lassen den englischen Vorgabetext stehen.
type Texts struct {
	Default          string // Schlüssel „Default“
	External         string // „External“
	Forced           string // „Forced“
	HearingImpaired  string // „HearingImpaired“
	Original         string // „Original“
	Undefined        string // „Undefined“
	ChapterNameValue string // „ChapterNameValue“, etwa „Kapitel {0}“
	// Language liefert den Anzeigenamen zu einem Sprachcode, "" wenn unbekannt.
	Language func(code string) string
}

func setText(p *string, v string) {
	if v != "" {
		*p = v
	}
}

// Finish füllt die Felder, die das Original berechnet statt speichert. Es ist auf frisch gelesene wie auf Spuren aus der
// Datenbank anwendbar und darf mehrfach aufgerufen werden.
func Finish(s *dto.MediaStream, t Texts) {
	if s.Type == dto.MediaStreamTypeAudio || s.Type == dto.MediaStreamTypeSubtitle {
		setText(&s.LocalizedDefault, t.Default)
		setText(&s.LocalizedExternal, t.External)
		if s.Language != "" && t.Language != nil {
			setText(&s.LocalizedLanguage, t.Language(s.Language))
		}
	}
	switch s.Type {
	case dto.MediaStreamTypeAudio:
		setText(&s.LocalizedOriginal, t.Original)
	case dto.MediaStreamTypeSubtitle:
		setText(&s.LocalizedUndefined, t.Undefined)
		setText(&s.LocalizedForced, t.Forced)
		setText(&s.LocalizedHearingImpaired, t.HearingImpaired)
	}
	s.AverageFrameRate, s.RealFrameRate = singleP(s.AverageFrameRate), singleP(s.RealFrameRate)
	s.ReferenceFrameRate = s.RealFrameRate
	if s.AverageFrameRate != nil && *s.AverageFrameRate < 1000 {
		s.ReferenceFrameRate = s.AverageFrameRate
	}
	s.AudioSpatialFormat = audioSpatialFormat(s)
	s.VideoRange, s.VideoRangeType = VideoColorRange(s)
	s.VideoDoViTitle = doViTitle(s)
	s.IsTextSubtitleStream = isSubtitleOf(s, IsTextFormat)
	s.SupportsExternalStream = supportsExternalStream(s)
	s.DisplayTitle = displayTitle(s)
}

// FinishAll wendet Finish auf alle Spuren an.
func FinishAll(list []dto.MediaStream, t Texts) {
	for i := range list {
		Finish(&list[i], t)
	}
}

// single liefert den kürzesten Dezimalwert der Zahl in einfacher Genauigkeit: Das Original rechnet und schreibt Bildraten als float.
func single(f float64) float64 {
	v, err := strconv.ParseFloat(strconv.FormatFloat(f, 'g', -1, 32), 64)
	if err != nil {
		return f
	}
	return v
}

func singleP(f *float64) *float64 {
	if f == nil {
		return nil
	}
	return dto.P(single(*f))
}

func isSubtitleOf(s *dto.MediaStream, is func(string) bool) bool {
	return s.Type == dto.MediaStreamTypeSubtitle && (s.Codec != "" || s.IsExternal) && is(s.Codec)
}

// IsPgsStream meldet eine PGS-Untertitelspur.
func IsPgsStream(s *dto.MediaStream) bool { return isSubtitleOf(s, IsPgsFormat) }

// IsVobSubStream meldet eine DVD-Untertitelspur.
func IsVobSubStream(s *dto.MediaStream) bool { return isSubtitleOf(s, IsVobSubFormat) }

// IsTextStream meldet eine Untertitelspur mit Text.
func IsTextStream(s *dto.MediaStream) bool { return isSubtitleOf(s, IsTextFormat) }

// IsExtractableStream meldet, ob die Untertitelspur als Datei herausgelöst werden kann.
func IsExtractableStream(s *dto.MediaStream) bool {
	return IsTextStream(s) || IsPgsStream(s) || IsVobSubStream(s)
}

// MediaSourceManager.StreamSupportsExternalStream
func supportsExternalStream(s *dto.MediaStream) bool {
	return s.IsExternal || IsTextStream(s) || IsPgsStream(s) || IsVobSubStream(s)
}

// IsTextFormat meldet ein textbasiertes Untertitelformat.
func IsTextFormat(codec string) bool {
	c := strings.ToLower(codec)
	return strings.Contains(c, "microdvd") ||
		!strings.Contains(c, "pgs") && !strings.Contains(c, "dvdsub") && !strings.Contains(c, "vobsub") && !strings.Contains(c, "dvbsub") && c != "sup" && c != "sub"
}

// IsPgsFormat meldet PGS (Blu-ray).
func IsPgsFormat(codec string) bool {
	c := strings.ToLower(codec)
	return strings.Contains(c, "pgs") || c == "sup"
}

// IsVobSubFormat meldet VobSub (DVD).
func IsVobSubFormat(codec string) bool {
	c := strings.ToLower(codec)
	return strings.Contains(c, "dvdsub") || strings.Contains(c, "vobsub")
}

// SupportsSubtitleConversionTo meldet, ob die Spur in das andere Textformat umgewandelt werden darf.
func SupportsSubtitleConversionTo(s *dto.MediaStream, codec string) bool {
	ssa := func(c string) bool { return strings.EqualFold(c, "ass") || strings.EqualFold(c, "ssa") }
	return IsTextStream(s) && !ssa(s.Codec) && !ssa(codec)
}

func audioSpatialFormat(s *dto.MediaStream) dto.AudioSpatialFormat {
	switch {
	case s.Type != dto.MediaStreamTypeAudio:
	case containsFold(s.Profile, "Dolby Atmos"):
		return dto.AudioSpatialFormatDolbyAtmos
	case containsFold(s.Profile, "DTS:X"):
		return dto.AudioSpatialFormatDTSX
	}
	return dto.AudioSpatialFormatNone
}

func doViTitle(s *dto.MediaStream) string {
	if dto.V(s.RpuPresentFlag) != 1 || dto.V(s.BlPresentFlag) != 1 {
		return ""
	}
	switch p := dto.V(s.DvProfile); p {
	case 4, 5, 7, 8, 9, 10:
		title := "Dolby Vision Profile " + strconv.Itoa(p)
		c := dto.V(s.DvBlSignalCompatibilityId)
		if c > 0 {
			title += "." + strconv.Itoa(c)
		}
		switch c {
		case 1, 6: // 6 heißt eigentlich Blu-ray, ist praktisch aber immer HDR10
			title += " (HDR10)"
		case 2:
			title += " (SDR)"
		case 4:
			title += " (HLG)"
		}
		return title
	}
	return ""
}

// VideoColorRange entspricht MediaStream.GetVideoColorRange.
func VideoColorRange(s *dto.MediaStream) (dto.VideoRange, dto.VideoRangeType) {
	if s.Type != dto.MediaStreamTypeVideo {
		return dto.VideoRangeUnknown, dto.VideoRangeTypeUnknown
	}
	isPq := strings.EqualFold(s.ColorTransfer, "smpte2084")
	isHlg := strings.EqualFold(s.ColorTransfer, "arib-std-b67")
	plus := dto.V(s.Hdr10PlusPresentFlag)
	base := dto.VideoRangeSDR // ungültiges DV bleibt nur dann HDR, wenn die Basisschicht PQ oder HLG meldet
	if isPq || isHlg {
		base = dto.VideoRangeHDR
	}
	profile, compat := -1, -1
	if s.DvProfile != nil {
		profile = *s.DvProfile
	}
	if s.DvBlSignalCompatibilityId != nil {
		compat = *s.DvBlSignalCompatibilityId
	}
	doVi := false
	switch profile {
	case 5, 7, 8, 10:
		switch compat {
		case 0, 1, 2, 4, 6:
			doVi = dto.V(s.RpuPresentFlag) == 1 && dto.V(s.BlPresentFlag) == 1
		}
	}
	switch strings.ToLower(s.CodecTag) {
	case "dovi", "dvh1", "dvhe", "dav1":
		doVi = true
	}
	if !doVi {
		switch {
		case isPq && plus:
			return dto.VideoRangeHDR, dto.VideoRangeTypeHDR10Plus
		case isPq:
			return dto.VideoRangeHDR, dto.VideoRangeTypeHDR10
		case isHlg:
			return dto.VideoRangeHDR, dto.VideoRangeTypeHLG
		}
		return dto.VideoRangeSDR, dto.VideoRangeTypeSDR
	}

	r, t := dto.VideoRangeSDR, dto.VideoRangeTypeSDR
	switch profile {
	case 5:
		r, t = dto.VideoRangeHDR, dto.VideoRangeTypeDOVI
	case 7:
		r, t = dto.VideoRangeHDR, dto.VideoRangeTypeDOVIWithEL
	case 8, 10:
		switch {
		case compat == 0 && profile == 10:
			r, t = dto.VideoRangeHDR, dto.VideoRangeTypeDOVI
		case compat == 1:
			r, t = dto.VideoRangeHDR, dto.VideoRangeTypeDOVIWithHDR10
		case compat == 2:
			r, t = dto.VideoRangeSDR, dto.VideoRangeTypeDOVIWithSDR
		case compat == 4:
			r, t = dto.VideoRangeHDR, dto.VideoRangeTypeDOVIWithHLG
		default: // entspricht nicht den Vorgaben von Dolby
			r, t = base, dto.VideoRangeTypeDOVIInvalid
		}
	}
	transfer := ""
	switch t {
	case dto.VideoRangeTypeDOVIWithHDR10, dto.VideoRangeTypeDOVIWithEL:
		transfer = "smpte2084"
	case dto.VideoRangeTypeDOVIWithHLG:
		transfer = "arib-std-b67"
	}
	if transfer != "" && (!strings.EqualFold(s.ColorSpace, "bt2020nc") || !strings.EqualFold(s.ColorTransfer, transfer) || !strings.EqualFold(s.ColorPrimaries, "bt2020")) {
		return base, dto.VideoRangeTypeDOVIInvalid
	}
	if plus {
		switch t {
		case dto.VideoRangeTypeDOVIWithHDR10:
			t = dto.VideoRangeTypeDOVIWithHDR10Plus
		case dto.VideoRangeTypeDOVIWithEL:
			t = dto.VideoRangeTypeDOVIWithELHDR10Plus
		}
	}
	return r, t
}

var resolutions = []struct {
	w, h int
	text string
}{
	{256, 144, "144"}, {426, 240, "240"}, {640, 360, "360"}, {682, 384, "384"}, {720, 404, "404"}, {854, 480, "480"},
	{960, 544, "540"}, {1024, 576, "576"}, {1280, 962, "720"}, {2560, 1440, "1080"}, {4096, 3072, "4K"}, {8192, 6144, "8K"},
}

func resolutionText(s *dto.MediaStream) string {
	if s.Width == nil || s.Height == nil {
		return ""
	}
	for _, r := range resolutions {
		if *s.Width <= r.w && *s.Height <= r.h {
			switch {
			case strings.HasSuffix(r.text, "K"):
				return r.text
			case s.IsInterlaced:
				return r.text + "i"
			}
			return r.text + "p"
		}
	}
	return ""
}

func friendlyAudioCodec(codec string) string {
	switch strings.ToLower(codec) {
	case "ac3":
		return "Dolby Digital"
	case "eac3":
		return "Dolby Digital+"
	case "dca":
		return "DTS"
	}
	return strings.ToUpper(codec)
}

func displayTitle(s *dto.MediaStream) string {
	var parts []string
	add := func(v string) {
		if v != "" {
			parts = append(parts, v)
		}
	}
	flag := func(on bool, text, fallback string) {
		if on && text == "" {
			text = fallback
		}
		if on {
			parts = append(parts, text)
		}
	}
	language := s.LocalizedLanguage
	if language == "" {
		language = s.Language
	}
	sep := " - "
	switch s.Type {
	case dto.MediaStreamTypeAudio:
		switch strings.ToLower(s.Language) {
		case "", "mis", "mul", "und", "zxx": // Sondercodes nicht anzeigen
		default:
			add(firstToUpper(language))
		}
		if s.Profile != "" && !strings.EqualFold(s.Profile, "lc") {
			add(s.Profile)
		} else {
			add(friendlyAudioCodec(s.Codec))
		}
		if s.ChannelLayout != "" {
			add(firstToUpper(s.ChannelLayout))
		} else if s.Channels != nil {
			add(strconv.Itoa(*s.Channels) + " ch")
		}
		flag(s.IsDefault, s.LocalizedDefault, "Default")
		flag(s.IsExternal, s.LocalizedExternal, "External")
		flag(s.IsOriginal, s.LocalizedOriginal, "Original")
	case dto.MediaStreamTypeVideo:
		sep = " "
		add(resolutionText(s))
		add(strings.ToUpper(s.Codec))
		if t := doViTitle(s); t != "" {
			add(t)
		} else if r, _ := VideoColorRange(s); r != dto.VideoRangeUnknown {
			add(string(r))
		}
	case dto.MediaStreamTypeSubtitle:
		if s.Language != "" {
			add(firstToUpper(language))
		} else {
			flag(true, s.LocalizedUndefined, "Und")
		}
		flag(s.IsHearingImpaired, s.LocalizedHearingImpaired, "Hearing Impaired")
		flag(s.IsDefault, s.LocalizedDefault, "Default")
		flag(s.IsForced, s.LocalizedForced, "Forced")
		add(strings.ToUpper(s.Codec))
		flag(s.IsExternal, s.LocalizedExternal, "External")
	default:
		return ""
	}
	if s.Title == "" {
		return strings.Join(parts, sep)
	}
	title := s.Title
	for _, p := range parts {
		if !containsFold(s.Title, p) {
			title += " - " + p
		}
	}
	return title
}
