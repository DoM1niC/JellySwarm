package dto

import "reflect"

// Vorgabewerte aus den Konstruktoren des Originals: Lässt ein Client ein Feld weg, gilt dieser Wert und nicht false oder 0.

func (p *ProfileCondition) SetDefaults() { p.IsRequired = true }

func (p *DeviceProfile) SetDefaults() {
	p.MaxStreamingBitrate, p.MaxStaticBitrate, p.MaxStaticMusicBitrate, p.MusicStreamingTranscodingBitrate = P(8000000), P(8000000), P(8000000), P(128000)
}

func (p *TranscodingProfile) SetDefaults() { p.EnableAudioVbrEncoding = true }

func (m *MediaSourceInfo) SetDefaults() {
	m.SupportsTranscoding, m.SupportsDirectStream, m.SupportsDirectPlay, m.SupportsProbing = true, true, true, true
	m.Formats, m.MediaStreams, m.MediaAttachments, m.RequiredHttpHeaders = []string{}, []MediaStream{}, []MediaAttachment{}, map[string]string{}
}

func (p *UserPolicy) SetDefaults() {
	*p = UserPolicy{
		IsHidden: true, EnableAllChannels: true, EnableAllDevices: true, EnableAllFolders: true, EnableContentDownloading: true, EnableMediaConversion: true,
		EnableMediaPlayback: true, EnablePlaybackRemuxing: true, EnablePublicSharing: true, EnableRemoteAccess: true, EnableSyncTranscoding: true,
		EnableAudioPlaybackTranscoding: true, EnableVideoPlaybackTranscoding: true, EnableLiveTvAccess: true, EnableLiveTvManagement: true,
		EnableSharedDeviceControl: true, EnableUserPreferenceAccess: true, LoginAttemptsBeforeLockout: -1, SyncPlayAccess: SyncPlayUserAccessTypeCreateAndJoinGroups,
		BlockedTags: []string{}, AllowedTags: []string{}, BlockUnratedItems: []UnratedItem{}, AccessSchedules: []AccessSchedule{}, EnabledChannels: []ID{},
		EnabledFolders: []ID{}, EnabledDevices: []string{}, EnableContentDeletionFromFolders: []string{},
	}
}

func (c *UserConfiguration) SetDefaults() {
	c.EnableNextEpisodeAutoPlay, c.RememberAudioSelections, c.RememberSubtitleSelections, c.HidePlayedInLatest, c.PlayDefaultAudioTrack = true, true, true, true, true
}

func (d *DisplayPreferencesDto) SetDefaults() {
	d.PrimaryImageHeight, d.PrimaryImageWidth, d.ShowBackdrop = 250, 250, true
}

func (p *CreatePlaylistDto) SetDefaults() { p.IsPublic = true }
func (p *GetProgramsDto) SetDefaults()    { p.EnableTotalRecordCount = true }
func (r *RepositoryInfo) SetDefaults()    { r.Enabled = true }
func (t *TunerHostInfo) SetDefaults() {
	t.IgnoreDts, t.AllowStreamSharing, t.AllowHWTranscoding, t.FallbackMaxStreamingBitrate = true, true, true, 30000000
}

func (l *ListingsProviderInfo) SetDefaults() {
	l.EnableAllTuners = true
	l.NewsCategories, l.SportsCategories = []string{"news", "journalism", "documentary", "current affairs"}, []string{"sports", "basketball", "baseball", "football"}
	l.KidsCategories, l.MovieCategories = []string{"kids", "family", "children", "childrens", "disney"}, []string{"movie"}
}

// SetDefaults setzt die Vorgaben einer Bibliothek.
func (o *LibraryOptions) SetDefaults() {
	*o = LibraryOptions{Enabled: true, EnablePhotos: true, EnableAutomaticSeriesGrouping: true, SeasonZeroDisplayName: "Specials", SkipSubtitlesIfAudioTrackMatches: true,
		RequirePerfectSubtitleMatch: true, SaveSubtitlesWithMedia: true, AllowEmbeddedSubtitles: EmbeddedSubtitleOptionsAllowAll, CustomTagDelimiters: List[string]{"/", "|", ";", `\`}}
}

// SetDefaults setzt in einem leeren Struct die Vorgabewerte seiner Art und in Aufzählungen den ersten Wert. Schon belegte Structs bleiben, wie sie sind.
func SetDefaults(v reflect.Value) {
	if !v.IsZero() {
		return
	}
	if d, ok := v.Addr().Interface().(interface{ SetDefaults() }); ok {
		d.SetDefaults()
	}
	for i := range v.NumField() {
		f := v.Field(i)
		if f.Kind() != reflect.String || f.Len() > 0 {
			continue
		}
		if e, ok := f.Interface().(interface{ Values() []string }); ok {
			f.SetString(e.Values()[0])
		}
	}
}
