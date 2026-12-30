package stream

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Kleine Gegenstücke zu .NET, bei denen Go sich anders verhält.

// equal vergleicht ohne Groß-/Kleinschreibung (OrdinalIgnoreCase).
func equal(a, b string) bool { return strings.EqualFold(a, b) }

func containsFold(l []string, s string) bool {
	return slices.ContainsFunc(l, func(x string) bool { return equal(x, s) })
}

func contains(s, part string) bool { return strings.Contains(strings.ToLower(s), part) }

// parseInt entspricht int.TryParse: 32 Bit, Leerraum außen erlaubt.
func parseInt(s string) (int, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
	return int(n), err == nil
}

// parseFloat entspricht double.TryParse mit Tausendertrennern, ohne die Sonderformen von Go (Hex, Inf, _).
func parseFloat(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.Trim(s, "0123456789+-.,eE") != "" || s[0] == ',' {
		return 0, false
	}
	f, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", ""), 64)
	return f, err == nil || math.IsInf(f, 0)
}

// parseBool entspricht bool.TryParse.
func parseBool(s string) (value, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

// formatFloat schreibt eine Zahl wie float/double.ToString(InvariantCulture); bits ist 32 oder 64.
func formatFloat(f float64, bits int) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return strconv.FormatFloat(f, 'f', -1, bits)
	}
	digits := 15
	if bits == 32 {
		digits = 7
	}
	mantissa, exp, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, bits), "e")
	e, _ := strconv.Atoi(exp)
	n := len(strings.TrimLeft(strings.Replace(mantissa, ".", "", 1), "-"))
	if e < -4 || e >= max(digits, n) {
		return mantissa + "E" + exp
	}
	return strconv.FormatFloat(f, 'f', -1, bits)
}

// formatBool schreibt „True“/„False“ wie bool.ToString().
func formatBool(b bool) string {
	if b {
		return "True"
	}
	return "False"
}

// roundInt entspricht Convert.ToInt32 (halbe Werte zur geraden Zahl).
func roundInt(f float64) int { return int(math.RoundToEven(f)) }

// def liefert für einen fehlenden Aufzählungswert den ersten, wie der Nullwert im Original.
func def[T dto.Enum](v T) T {
	if v == "" {
		return T(v.Values()[0])
	}
	return v
}

func completeConditions(l []dto.ProfileCondition) []dto.ProfileCondition {
	l = slices.Clone(l)
	for i := range l {
		l[i].Condition, l[i].Property = def(l[i].Condition), def(l[i].Property)
	}
	return l
}

// completeProfile liefert eine Kopie, in der alle Aufzählungen gesetzt sind.
func completeProfile(p *dto.DeviceProfile) *dto.DeviceProfile {
	q := *p
	q.DirectPlayProfiles = slices.Clone(p.DirectPlayProfiles)
	for i := range q.DirectPlayProfiles {
		x := &q.DirectPlayProfiles[i]
		x.Type = def(x.Type)
	}
	q.TranscodingProfiles = slices.Clone(p.TranscodingProfiles)
	for i := range q.TranscodingProfiles {
		x := &q.TranscodingProfiles[i]
		x.Type, x.Protocol, x.Context, x.TranscodeSeekInfo = def(x.Type), def(x.Protocol), def(x.Context), def(x.TranscodeSeekInfo)
		x.Conditions = completeConditions(x.Conditions)
	}
	q.ContainerProfiles = slices.Clone(p.ContainerProfiles)
	for i := range q.ContainerProfiles {
		x := &q.ContainerProfiles[i]
		x.Type, x.Conditions = def(x.Type), completeConditions(x.Conditions)
	}
	q.CodecProfiles = slices.Clone(p.CodecProfiles)
	for i := range q.CodecProfiles {
		x := &q.CodecProfiles[i]
		x.Type, x.Conditions, x.ApplyConditions = def(x.Type), completeConditions(x.Conditions), completeConditions(x.ApplyConditions)
	}
	q.SubtitleProfiles = slices.Clone(p.SubtitleProfiles)
	for i := range q.SubtitleProfiles {
		x := &q.SubtitleProfiles[i]
		x.Method = def(x.Method)
	}
	return &q
}

// completeSource setzt fehlende Aufzählungen der Quelle.
func completeSource(s *dto.MediaSourceInfo) {
	s.Protocol, s.Type, s.TranscodingSubProtocol = def(s.Protocol), def(s.Type), def(s.TranscodingSubProtocol)
	for i := range s.MediaStreams {
		s.MediaStreams[i].Type = def(s.MediaStreams[i].Type)
	}
}
