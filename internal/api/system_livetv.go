package api

import (
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Live-TV und Kanäle gibt es auf diesem Server nicht. Lesende Anfragen bekommen gültige leere Antworten, damit Clients ohne Fehler laden,
// schreibende 501. Eine vorhandene livetv.xml bleibt unangetastet.

const noLiveTV = "Dieser Server unterstützt kein Live-TV."

func (y *system) registerLiveTV() {
	fest := func(v any) Handler { return func(c *Ctx) error { return c.JSON(v) } }
	fehlt := func(*Ctx) error { return ErrNotFound }
	leer := func(v any) Handler { // die Angabe eines fremden Benutzers bleibt Administratoren vorbehalten
		return func(c *Ctx) error {
			if _, err := c.UserFor("userId"); err != nil {
				return err
			}
			return c.JSON(v)
		}
	}
	for _, op := range []string{"GetLiveTvChannels", "GetLiveTvPrograms", "GetPrograms", "GetRecommendedPrograms", "GetRecordings", "GetRecordingsSeries",
		"GetRecordingGroups", "GetRecordingFolders", "GetChannels", "GetLatestChannelItems"} {
		y.on(op, leer(dto.BaseItemDtoQueryResult{}))
	}
	for _, op := range []string{"GetChannel", "GetProgram", "GetRecording", "GetSeriesTimer", "GetLiveRecordingFile", "GetLiveStreamFile"} {
		y.on(op, fehlt)
	}
	for _, op := range []string{"SetChannelMapping", "AddListingProvider", "DeleteListingProvider", "DeleteRecording", "CreateSeriesTimer", "CancelSeriesTimer", "UpdateSeriesTimer",
		"CreateTimer", "CancelTimer", "UpdateTimer", "AddTunerHost", "DeleteTunerHost", "ResetTuner"} {
		y.on(op, unsupported(noLiveTV))
	}
	unbekannt := func(c *Ctx) error { c.ID("channelId"); return Bad("Unbekannter Kanal") }
	y.on("GetChannelFeatures", unbekannt)
	y.on("GetChannelItems", unbekannt)
	y.on("GetAllChannelFeatures", fest([]dto.ChannelFeatures{}))

	y.on("GetLiveTvInfo", fest(dto.LiveTvInfo{}))
	y.on("GetGuideInfo", func(c *Ctx) error {
		n := time.Now()
		return c.JSON(dto.GuideInfo{StartDate: dto.At(n), EndDate: dto.At(n.AddDate(0, 0, 7))})
	})
	y.on("GetTimers", fest(dto.TimerInfoDtoQueryResult{}))
	y.on("GetSeriesTimers", fest(dto.SeriesTimerInfoDtoQueryResult{}))
	y.on("GetTimer", fest(nil))
	y.on("GetDefaultTimer", func(c *Ctx) error {
		return c.JSON(dto.SeriesTimerInfoDto{Type: "SeriesTimer", ServerId: y.ID, RecordAnyTime: true, SkipEpisodesInLibrary: true, RecordNewOnly: true, DayPattern: dto.P(dto.DayPatternDaily),
			KeepUntil: dto.KeepUntilUntilDeleted, ImageTags: map[string]string{},
			Days: []dto.DayOfWeek{dto.DayOfWeekSunday, dto.DayOfWeekMonday, dto.DayOfWeekTuesday, dto.DayOfWeekWednesday, dto.DayOfWeekThursday, dto.DayOfWeekFriday, dto.DayOfWeekSaturday}})
	})
	y.on("GetTunerHostTypes", fest([]dto.NameIdPair{{Name: "HD Homerun", Id: "hdhomerun"}, {Name: "M3U Tuner", Id: "m3u"}}))
	y.on("DiscoverTuners", fest([]dto.TunerHostInfo{}))
	y.on("DiscvoverTuners", fest([]dto.TunerHostInfo{}))
	y.on("GetDefaultListingProvider", func(c *Ctx) error {
		p := dto.ListingsProviderInfo{EnabledTuners: []string{}, ChannelMappings: []dto.NameValuePair{}}
		p.SetDefaults()
		return c.JSON(p)
	})
	y.on("GetLineups", fest([]dto.NameIdPair{}))
	y.on("GetSchedulesDirectCountries", fest(map[string]any{}))
	y.on("GetChannelMappingOptions", fest(dto.ChannelMappingOptionsDto{}))
}
