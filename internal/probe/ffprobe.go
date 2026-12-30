package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Request beschreibt, was gelesen werden soll. Von Source zählen Path, Protocol, VideoType, IsoType, AnalyzeDurationMs und
// RequiredHttpHeaders.
type Request struct {
	Source   *dto.MediaSourceInfo
	IsAudio  bool // Musik, Hörbuch …: Bilder werden zu eingebetteten Bildern, Musik-Tags werden gelesen
	Chapters bool
}

// Info ist das Ergebnis (MediaInfo im Original).
type Info struct {
	Path          string
	Protocol      dto.MediaProtocol
	VideoType     *dto.VideoType
	Container     string
	RunTimeTicks  *int64
	Bitrate       *int
	Size          *int64
	Timestamp     *dto.TransportStreamTimestamp
	Video3DFormat *dto.Video3DFormat
	Streams       []dto.MediaStream
	Attachments   []dto.MediaAttachment
	Chapters      []store.Chapter

	// Tags sind die Tags des Containers, ergänzt um die der ersten passenden Spur; Schlüssel klein geschrieben.
	Tags Tags

	Name                      string
	SortName                  string
	Overview                  string
	ShowName                  string
	Album                     string
	Artists                   []string
	AlbumArtists              []string
	Studios                   []string
	Genres                    []string
	People                    []store.Person
	IndexNumber               *int
	ParentIndexNumber         *int
	ProductionYear            *int
	PremiereDate              *dto.Time
	OfficialRating            string
	OfficialRatingDescription string
	ProviderIDs               map[string]string
}

// Tags ist ein Verzeichnis mit klein geschriebenen Schlüsseln; bei mehrfach vorhandenen gilt der erste.
type Tags map[string]string

// Get liest ohne Rücksicht auf Groß-/Kleinschreibung.
func (t Tags) Get(key string) string { return t[strings.ToLower(key)] }

// First liefert den ersten nicht leeren Wert.
func (t Tags) First(keys ...string) string {
	for _, k := range keys {
		if v := t.Get(k); !isSpace(v) {
			return v
		}
	}
	return ""
}

// UnmarshalJSON liest das Objekt in der Reihenfolge der Datei, damit bei gleichen Schlüsseln der erste gewinnt.
func (t *Tags) UnmarshalJSON(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	tok, err := d.Token()
	if err != nil {
		return err
	}
	if tok != json.Delim('{') {
		return nil // null
	}
	*t = Tags{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return err
		}
		var v text
		if err := d.Decode(&v); err != nil {
			return err
		}
		k, _ := key.(string)
		if k = strings.ToLower(k); v != "" {
			if _, ok := (*t)[k]; !ok {
				(*t)[k] = string(v)
			}
		}
	}
	return nil
}

// text nimmt auch Zahlen und Wahrheitswerte an, number auch Zahlen in Anführungszeichen (wie JsonDefaults im Original).
type text string

func (t *text) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*t = text(s)
		return nil
	}
	if string(b) != "null" && len(b) > 0 && b[0] != '{' && b[0] != '[' {
		*t = text(b)
	}
	return nil
}

type number struct{ p *int64 }

func (n *number) UnmarshalJSON(b []byte) error {
	if s := strings.Trim(string(b), `"`); s != "null" {
		if n.p = parseLongPtr(s); n.p == nil {
			if f, err := strconv.ParseFloat(s, 64); err == nil {
				n.p = dto.P(int64(f))
			}
		}
	}
	return nil
}

func (n number) ptr() *int {
	if n.p == nil {
		return nil
	}
	return dto.P(int(*n.p))
}

func (n number) value() int { return int(dto.V(n.p)) }

type flag struct{ p *bool }

func (f *flag) UnmarshalJSON(b []byte) error {
	switch strings.ToLower(strings.Trim(string(b), `"`)) {
	case "true", "1":
		f.p = dto.P(true)
	case "false", "0":
		f.p = dto.P(false)
	}
	return nil
}

type rawSideData struct {
	Type            text   `json:"side_data_type"`
	DvVersionMajor  number `json:"dv_version_major"`
	DvVersionMinor  number `json:"dv_version_minor"`
	DvProfile       number `json:"dv_profile"`
	DvLevel         number `json:"dv_level"`
	RpuPresent      number `json:"rpu_present_flag"`
	ElPresent       number `json:"el_present_flag"`
	BlPresent       number `json:"bl_present_flag"`
	DvCompatibility number `json:"dv_bl_signal_compatibility_id"`
	Rotation        number `json:"rotation"`
}

type rawStream struct {
	Index              number            `json:"index"`
	Profile            text              `json:"profile"`
	CodecName          text              `json:"codec_name"`
	CodecType          text              `json:"codec_type"`
	SampleRate         text              `json:"sample_rate"`
	Channels           number            `json:"channels"`
	ChannelLayout      text              `json:"channel_layout"`
	AvgFrameRate       text              `json:"avg_frame_rate"`
	RFrameRate         text              `json:"r_frame_rate"`
	Duration           text              `json:"duration"`
	BitRate            text              `json:"bit_rate"`
	Width              number            `json:"width"`
	Height             number            `json:"height"`
	Refs               number            `json:"refs"`
	DisplayAspectRatio text              `json:"display_aspect_ratio"`
	SampleAspectRatio  text              `json:"sample_aspect_ratio"`
	Tags               Tags              `json:"tags"`
	BitsPerSample      number            `json:"bits_per_sample"`
	BitsPerRawSample   number            `json:"bits_per_raw_sample"`
	PixelFormat        text              `json:"pix_fmt"`
	Level              number            `json:"level"`
	TimeBase           text              `json:"time_base"`
	CodecTimeBase      text              `json:"codec_time_base"`
	CodecTagString     text              `json:"codec_tag_string"`
	IsAvc              flag              `json:"is_avc"`
	NalLengthSize      text              `json:"nal_length_size"`
	FieldOrder         text              `json:"field_order"`
	Disposition        map[string]number `json:"disposition"`
	ColorRange         text              `json:"color_range"`
	ColorSpace         text              `json:"color_space"`
	ColorTransfer      text              `json:"color_transfer"`
	ColorPrimaries     text              `json:"color_primaries"`
	SideData           []rawSideData     `json:"side_data_list"`
}

type rawFormat struct {
	FormatName text `json:"format_name"`
	Duration   text `json:"duration"`
	Size       text `json:"size"`
	BitRate    text `json:"bit_rate"`
	Tags       Tags `json:"tags"`
}

type rawChapter struct {
	StartTime text `json:"start_time"`
	Tags      Tags `json:"tags"`
}

type rawFrame struct {
	StreamIndex number        `json:"stream_index"`
	SideData    []rawSideData `json:"side_data_list"`
}

type rawResult struct {
	Streams  []rawStream  `json:"streams"`
	Format   *rawFormat   `json:"format"`
	Chapters []rawChapter `json:"chapters"`
	Frames   []rawFrame   `json:"frames"`
}

func parseResult(b []byte) (*rawResult, error) {
	var r rawResult
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("ffprobe-Antwort nicht lesbar: %w", err)
	}
	return &r, nil
}

func defaultProtocol(p dto.MediaProtocol) dto.MediaProtocol {
	if p == "" {
		return dto.MediaProtocolFile
	}
	return p
}

// inputArgument entspricht EncodingUtils.GetInputArgument.
func inputArgument(prefix string, files []string, protocol dto.MediaProtocol) string {
	switch {
	case defaultProtocol(protocol) != dto.MediaProtocolFile:
		return files[0]
	case len(files) > 1:
		return "concat:" + strings.Join(files, "|")
	case strings.Contains(files[0], "://"):
		return files[0]
	}
	return prefix + ":" + files[0]
}

// InputArgument liefert den Wert für -i zu einer Datei der Medienquelle.
func InputArgument(path string, source *dto.MediaSourceInfo) string {
	prefix := "file"
	if dto.V(source.IsoType) == dto.IsoTypeBluRay {
		prefix = "bluray"
	}
	return inputArgument(prefix, []string{path}, source.Protocol)
}

func headerValue(h map[string]string, name string) (string, bool) {
	for k, v := range h {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return "", false
}

var numberArg = regexp.MustCompile(`^[0-9]+[A-Za-z]{0,3}$`)

// probeArguments entspricht MediaEncoder.GetExtraArguments und GetMediaInfoInternal.
func (s *Service) probeArguments(r Request) []string {
	src := r.Source
	args := s.extraArguments(src)
	input := InputArgument(src.Path, src)
	if dto.V(src.VideoType) == dto.VideoTypeBluRay {
		input = "bluray:" + src.Path
	}
	args = append(args, "-i", input, "-threads", strconv.Itoa(s.threads()), "-v", "warning",
		"-print_format", "json", "-show_streams")
	if r.Chapters {
		args = append(args, "-show_chapters")
	}
	args = append(args, "-show_format")
	if c := s.Capabilities(); c != nil && c.FirstVideoFrame && !r.IsAudio && defaultProtocol(src.Protocol) == dto.MediaProtocolFile {
		args = append(args, "-show_frames", "-only_first_vframe")
	}
	return args
}

func (s *Service) extraArguments(src *dto.MediaSourceInfo) []string {
	var args []string
	if ms := dto.V(src.AnalyzeDurationMs); ms > 0 {
		args = append(args, "-analyzeduration", strconv.FormatInt(int64(ms)*1000, 10))
	} else if numberArg.MatchString(s.cfg.AnalyzeDuration) {
		args = append(args, "-analyzeduration", s.cfg.AnalyzeDuration)
	}
	if numberArg.MatchString(s.cfg.ProbeSize) {
		args = append(args, "-probesize", s.cfg.ProbeSize)
	}
	if ua, ok := headerValue(src.RequiredHttpHeaders, "User-Agent"); ok {
		args = append(args, "-user_agent", strings.NewReplacer("\r", "", "\n", "").Replace(ua))
	}
	if src.Protocol == dto.MediaProtocolRtsp {
		args = append(args, "-rtsp_transport", "tcp+udp", "-rtsp_flags", "prefer_tcp")
	}
	return args
}

// Probe liest ein Medium mit ffprobe und liefert das normalisierte Ergebnis samt berechneter Felder. Bei DVD-Ordnern gilt die
// erste Datei des Hauptfilms, die Laufzeit ist die Summe aller Dateien.
func (s *Service) Probe(ctx context.Context, r Request) (*Info, error) {
	if r.Source == nil || r.Source.Path == "" {
		return nil, errors.New("Pfad fehlt")
	}
	if dto.V(r.Source.VideoType) == dto.VideoTypeDvd {
		return s.probeDVD(ctx, r)
	}
	if err := s.heavy.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer s.heavy.Release(1)
	out, err := run(ctx, s.log, command{tool: s.cfg.FFprobePath, args: s.probeArguments(r), timeout: probeTimeout, maxOut: maxProbeOutput})
	var exit *ExitError
	if err != nil && !errors.As(err, &exit) {
		return nil, err
	}
	raw, perr := parseResult(out.stdout)
	if perr != nil {
		if err != nil {
			return nil, err
		}
		return nil, perr
	}
	if raw.Streams == nil && raw.Format == nil {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("ffprobe lieferte weder Spuren noch Format")
	}
	for i := range raw.Streams {
		st := &raw.Streams[i]
		if st.DisplayAspectRatio == "0:1" {
			st.DisplayAspectRatio = ""
		}
		if st.SampleAspectRatio == "0:1" {
			st.SampleAspectRatio = ""
		}
	}
	info := s.normalize(raw, r.Source.VideoType, r.IsAudio, r.Source.Path, defaultProtocol(r.Source.Protocol))
	FinishAll(info.Streams, s.cfg.Texts)
	return info, nil
}
