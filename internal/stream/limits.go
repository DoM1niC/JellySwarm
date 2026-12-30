package stream

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// applyConditions überträgt die Bedingungen des Geräts auf die Umwandlung (ApplyTranscodingConditions).
// qualifier ist der Zielcodec; ohne ihn entfallen Vorgaben, die nur für einen Codec Sinn ergeben.
func (i *Info) applyConditions(conditions []dto.ProfileCondition, qualifier string) {
	for n := range conditions {
		c := &conditions[n]
		// „mindestens“ lässt sich beim Umwandeln nicht ausdrücken.
		if c.Value == "" || c.Condition == dto.ProfileConditionTypeGreaterThanEqual {
			continue
		}
		option := func(name string, current *int) {
			if v := limitInt(c, current); v != nil {
				i.SetOption(qualifier, name, strconv.Itoa(*v))
			}
		}
		field := func(f **int) {
			if v := limitInt(c, *f); v != nil {
				*f = v
			}
		}
		switch c.Property {
		case dto.ProfileConditionValueAudioBitrate:
			field(&i.AudioBitrate)
		case dto.ProfileConditionValueAudioSampleRate:
			field(&i.AudioSampleRate)
		case dto.ProfileConditionValueVideoBitrate:
			field(&i.VideoBitrate)
		case dto.ProfileConditionValueWidth:
			field(&i.MaxWidth)
		case dto.ProfileConditionValueHeight:
			field(&i.MaxHeight)
		case dto.ProfileConditionValueVideoFramerate:
			if f, ok := parseFloat(c.Value); ok {
				if v := limit(c, float32(f), i.MaxFramerate); v != nil {
					i.MaxFramerate = v
				}
			}
		case dto.ProfileConditionValueAudioChannels:
			option("audiochannels", i.targetChannels(qualifier))
		case dto.ProfileConditionValueRefFrames:
			option("maxrefframes", i.targetInt(qualifier, "maxrefframes"))
		case dto.ProfileConditionValueVideoBitDepth:
			option("videobitdepth", i.targetInt(qualifier, "videobitdepth"))
		case dto.ProfileConditionValueVideoLevel:
			if num, ok := parseInt(c.Value); ok && qualifier != "" {
				if v := limit(c, float64(num), i.targetLevel(qualifier)); v != nil {
					i.SetOption(qualifier, "level", formatFloat(*v, 64))
				}
			}
		case dto.ProfileConditionValueIsAvc:
			if requires(c, true) {
				i.RequireAVC = true
			}
		case dto.ProfileConditionValueIsAnamorphic:
			// Das Original verlangt „nicht anamorph“ ausgerechnet bei Equals=true; so bleibt die Adresse gleich.
			if requires(c, true) {
				i.RequireNonAnamorphic = true
			}
		case dto.ProfileConditionValueIsInterlaced:
			if requires(c, false) {
				i.SetOption(qualifier, "deinterlace", "true")
			}
		case dto.ProfileConditionValueVideoProfile:
			values := slices.DeleteFunc(strings.Split(c.Value, "|"), func(s string) bool { return s == "" })
			i.limitList(c, qualifier, "profile", values, func(a, b string) bool { return a == b })
		case dto.ProfileConditionValueVideoRangeType:
			values := splitTrim(c.Value)
			if c.Condition == dto.ProfileConditionTypeNotEquals && qualifier != "" {
				rest := slices.DeleteFunc(dto.VideoRangeType("").Values(), func(s string) bool { return slices.Contains(values, s) })
				i.SetOption(qualifier, "rangetype", strings.Join(rest, ","))
			}
			i.limitList(c, qualifier, "rangetype", values, equal)
		case dto.ProfileConditionValueVideoCodecTag:
			i.limitList(c, qualifier, "codectag", splitTrim(c.Value), equal)
		case dto.ProfileConditionValueVideoRotation:
			i.limitList(c, qualifier, "rotation", splitTrim(c.Value), equal)
		}
	}
}

// limit liefert den Wert, den eine Bedingung erzwingt; nil, wenn sie nichts ändert.
func limit[T cmp.Ordered](c *dto.ProfileCondition, num T, current *T) *T {
	switch c.Condition {
	case dto.ProfileConditionTypeEquals:
		return &num
	case dto.ProfileConditionTypeLessThanEqual:
		if current != nil {
			num = min(num, *current)
		}
		return &num
	}
	return nil
}

func limitInt(c *dto.ProfileCondition, current *int) *int {
	num, ok := parseInt(c.Value)
	if !ok {
		return nil
	}
	return limit(c, num, current)
}

// requires meldet, ob die Bedingung genau den Wert want verlangt.
func requires(c *dto.ProfileCondition, want bool) bool {
	v, ok := parseBool(c.Value)
	return ok && (v == want && c.Condition == dto.ProfileConditionTypeEquals || v != want && c.Condition == dto.ProfileConditionTypeNotEquals)
}

// limitList setzt die erlaubten Werte; ein schon gesetzter bleibt, wenn er dazugehört.
func (i *Info) limitList(c *dto.ProfileCondition, qualifier, name string, values []string, same func(a, b string) bool) {
	if qualifier == "" || c.Condition != dto.ProfileConditionTypeEquals && c.Condition != dto.ProfileConditionTypeEqualsAny {
		return
	}
	value := strings.Join(values, ",")
	if c.Condition == dto.ProfileConditionTypeEqualsAny {
		current := i.Option(qualifier, name)
		if current != "" && slices.ContainsFunc(values, func(v string) bool { return same(v, current) }) {
			value = current
		}
	}
	i.SetOption(qualifier, name, value)
}

// resolutions: bis zu welcher Bitrate (SDR, H.264, 30 Bilder/s) welche Breite sinnvoll ist.
var resolutions = []struct{ width, bitrate int }{
	{416, 365_000},
	{640, 730_000},
	{768, 1_100_000},
	{960, 3_000_000},
	{1280, 6_000_000},
	{1920, 13_500_000},
	{2560, 28_000_000},
	{3840, 50_000_000},
}

// NormalizeResolution verkleinert das Bild passend zur Zielbitrate (ResolutionNormalizer).
// h264Bitrate ist die Zielbitrate, umgerechnet auf H.264.
func NormalizeResolution(inputBitrate *int, outputBitrate, h264Bitrate int, maxWidth, maxHeight *int, targetFPS *float32) (width, height *int) {
	// Ändert sich die Bitrate nicht, bleibt auch die Auflösung.
	if inputBitrate != nil && outputBitrate >= *inputBitrate && (maxWidth != nil || maxHeight != nil) {
		return maxWidth, maxHeight
	}
	fps := float32(30)
	if targetFPS != nil {
		fps = *targetFPS
	}
	scale := 30 / fps
	if fps > 30 {
		scale = 1 / float32(math.Sqrt(float64(fps/30)))
	}
	reference := roundInt(float64(float32(h264Bitrate) * scale))
	for _, r := range resolutions {
		if reference > r.bitrate {
			continue
		}
		w := r.width
		if maxWidth != nil {
			w = min(w, *maxWidth)
		}
		if maxWidth == nil || *maxWidth != w {
			maxHeight = nil
		}
		return &w, maxHeight
	}
	return maxWidth, maxHeight
}
