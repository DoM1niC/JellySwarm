// Package stream entscheidet, wie ein Client eine Quelle bekommt: unverändert (DirectPlay), umgepackt
// (DirectStream) oder umgewandelt (Transcode). Übertragung von MediaBrowser.Model/Dlna, MediaStreamSelector
// und MediaInfoHelper aus Jellyfin 12.4.
//
// Quellen (dto.MediaSourceInfo) werden dabei verändert wie im Original; wer sie zwischenspeichert, übergibt eine Kopie.
package stream

import (
	"fmt"
	"log/slog"
	"slices"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// TranscoderSupport sagt, was ffmpeg und die Einstellungen hergeben. nil heißt: nichts davon.
type TranscoderSupport interface {
	CanEncodeToAudioCodec(codec string) bool
	CanExtractSubtitles(codec string) bool
}

type noSupport struct{}

func (noSupport) CanEncodeToAudioCodec(string) bool { return false }
func (noSupport) CanExtractSubtitles(string) bool   { return false }

// AudioIndexSource sagt, woher DefaultAudioStreamIndex einer Quelle stammt (Flags).
type AudioIndexSource int

const (
	AudioIndexNone     AudioIndexSource = 0
	AudioIndexDefault  AudioIndexSource = 1 << 0
	AudioIndexLanguage AudioIndexSource = 1 << 1
	AudioIndexUser     AudioIndexSource = 1 << 2
)

// Options entspricht MediaOptions. Alle Wahrheitswerte sind ausdrücklich zu setzen.
type Options struct {
	EnableDirectPlay, EnableDirectStream       bool
	ForceDirectPlay, ForceDirectStream         bool
	AllowAudioStreamCopy, AllowVideoStreamCopy bool
	AlwaysBurnInSubtitleWhenTranscoding        bool

	ItemID        dto.ID
	MediaSources  []*dto.MediaSourceInfo
	MediaSourceID string
	Profile       *dto.DeviceProfile
	DeviceID      string
	Context       dto.EncodingContext // leer = Streaming
	Support       TranscoderSupport

	// AudioIndexSource gehört zu DefaultAudioStreamIndex der Quellen; im Original ein internes Feld der Quelle.
	AudioIndexSource AudioIndexSource

	MaxAudioChannels, MaxBitrate, AudioTranscodingBitrate *int
	AudioStreamIndex, SubtitleStreamIndex                 *int
}

// maxBitrate liefert die Grenze aus der Anfrage oder dem Geräteprofil.
func (o *Options) maxBitrate(audio bool) *int {
	switch {
	case o.MaxBitrate != nil:
		return o.MaxBitrate
	case o.Context != dto.EncodingContextStatic:
		return o.Profile.MaxStreamingBitrate
	case audio && o.Profile.MaxStaticMusicBitrate != nil:
		return o.Profile.MaxStaticMusicBitrate
	}
	return o.Profile.MaxStaticBitrate
}

// prepare prüft die Angaben und ergänzt fehlende Aufzählungswerte.
func (o *Options) prepare(video bool) error {
	switch {
	case o.ItemID.IsEmpty() && o.DeviceID == "":
		return fmt.Errorf("stream: DeviceID fehlt")
	case o.Profile == nil:
		return fmt.Errorf("stream: Geräteprofil fehlt")
	case video && o.MediaSourceID == "" && (o.AudioStreamIndex != nil || o.SubtitleStreamIndex != nil):
		return fmt.Errorf("stream: MediaSourceID fehlt, obwohl eine Spur gewählt ist")
	}
	o.Context = def(o.Context)
	o.Profile = completeProfile(o.Profile)
	if o.Support == nil {
		o.Support = noSupport{}
	}
	for _, s := range o.MediaSources {
		completeSource(s)
	}
	return nil
}

// invalid ist ein Fehler in Geräteprofil oder Quelle, der tief in der Prüfung auffällt (im Original eine Ausnahme).
type invalid string

func (e invalid) Error() string { return "stream: " + string(e) }

func catch(err *error) {
	switch e := recover().(type) {
	case nil:
	case invalid:
		*err = e
	default:
		panic(e)
	}
}

// BestVideo wählt Quelle und Weg für ein Video (GetOptimalVideoStream). nil: nichts passt.
func BestVideo(o Options) (*Info, error) { return best(o, true, (*Options).buildVideo) }

// BestAudio wählt Quelle und Weg für Musik (GetOptimalAudioStream). nil: nichts passt.
func BestAudio(o Options) (*Info, error) { return best(o, false, (*Options).buildAudio) }

func best(o Options, video bool, build func(*Options, *dto.MediaSourceInfo) *Info) (info *Info, err error) {
	defer catch(&err)
	if err := o.prepare(video); err != nil {
		return nil, err
	}
	var all []*Info
	for _, src := range o.MediaSources {
		if o.MediaSourceID != "" && !equal(src.Id, o.MediaSourceID) {
			continue
		}
		i := build(&o, src)
		if i == nil {
			continue
		}
		i.DeviceID = o.DeviceID
		if o.Profile.Id != nil {
			i.DeviceProfileID = o.Profile.Id.String()
		}
		all = append(all, i)
	}
	if len(all) == 0 {
		return nil, nil
	}
	limit := int64(dto.V(o.maxBitrate(!video)))
	slices.SortStableFunc(all, func(a, b *Info) int { return slices.Compare(a.rank(limit), b.rank(limit)) })
	info = all[0]
	slog.Debug("Wiedergabe entschieden", "profil", o.Profile.Name, "quelle", info.MediaSourceID(), "weg", info.PlayMethod, "gründe", info.TranscodeReasons)
	return info, nil
}

// rank ordnet mehrere Quellen, kleiner ist besser.
func (i *Info) rank(maxBitrate int64) []int64 {
	file := i.MediaSource.Protocol == dto.MediaProtocolFile
	var distance int64
	if maxBitrate > 0 && i.MediaSource.Bitrate != nil {
		distance = max(int64(*i.MediaSource.Bitrate)-maxBitrate, maxBitrate-int64(*i.MediaSource.Bitrate))
	}
	return []int64{
		// Nichts schlägt eine Datei, die unverändert läuft.
		order(i.PlayMethod == dto.PlayMethodDirectPlay && file),
		// Umpacken einer Datei gilt als so gut wie die direkte Wiedergabe einer fremden Adresse.
		order(i.PlayMethod != dto.PlayMethodTranscode),
		order(file),
		distance,
	}
}

func order(first bool) int64 {
	if first {
		return 0
	}
	return 1
}
