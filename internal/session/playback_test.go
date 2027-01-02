package session

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const sekunde = dto.TicksPerSecond

// SessionInfoTests: Die Stelle läuft weiter, die zuletzt gemeldete bleibt gemerkt.
func TestAutomaticProgress(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		e := neu(t, nil)
		id := e.sitzung("tv", e.admin)
		stelle := func(pos int64, checkIn int64) {
			t.Helper()
			e.Manager.mu.Lock()
			defer e.Manager.mu.Unlock()
			s := e.byID[id]
			if dto.V(s.play.PositionTicks) != pos || dto.V(s.checkInPos) != checkIn {
				t.Errorf("Stelle %d, gemeldet %d; erwartet %d, %d", dto.V(s.play.PositionTicks), dto.V(s.checkInPos), pos, checkIn)
			}
		}
		e.ok(e.PlaybackStart(t.Context(), id, dto.PlaybackStartInfo{ItemId: matrix, PositionTicks: dto.P[int64](123456789)}))
		stelle(123456789, 123456789)
		time.Sleep(2500 * time.Millisecond)
		synctest.Wait()
		stelle(123456789+2*sekunde, 123456789)
		e.ok(e.PlaybackProgress(t.Context(), id, dto.PlaybackProgressInfo{ItemId: matrix, PositionTicks: dto.P[int64](314159265), IsPaused: true}))
		time.Sleep(10 * time.Second)
		synctest.Wait()
		stelle(314159265, 314159265)
		// nicht über das Ende hinaus (Matrix: 60 s)
		e.ok(e.PlaybackProgress(t.Context(), id, dto.PlaybackProgressInfo{ItemId: matrix, PositionTicks: dto.P(57 * sekunde)}))
		time.Sleep(10 * time.Second)
		synctest.Wait()
		stelle(59*sekunde, 57*sekunde)
	})
}

// IdlePlaybackTests: Verstummt ein Client, endet die Wiedergabe an der zuletzt gemeldeten Stelle, nicht an der geschätzten.
func TestIdlePlaybackStops(t *testing.T) {
	t.Parallel()
	for _, pos := range []*int64{nil, dto.P[int64](123456789)} {
		blase(t, func(t *testing.T) {
			e := neu(t, nil)
			id := e.sitzung("tv", e.admin)
			e.ok(e.PlaybackStart(t.Context(), id, dto.PlaybackStartInfo{ItemId: matrix, PositionTicks: pos}))
			time.Sleep(idleCheck + time.Second)
			synctest.Wait()
			l := e.stopps()
			if len(l) != 1 || (l[0].PositionTicks == nil) != (pos == nil) || dto.V(l[0].PositionTicks) != dto.V(pos) {
				t.Fatalf("%+v", l)
			}
			if s, _ := e.Get(id); s.NowPlayingItem != nil {
				t.Error("läuft noch")
			}
			time.Sleep(3 * idleCheck)
			synctest.Wait()
			if e.idle != nil {
				t.Error("Prüfung läuft ohne Wiedergabe weiter")
			}
		})
	}
}

func TestInactivePlaybackStops(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		e := neu(t, func(k *dto.ServerConfiguration) { k.InactiveSessionThreshold = 3 })
		id := e.sitzung("tv", e.admin)
		h := e.horche(id, e.admin)
		melde := func(minuten int, pause bool) {
			for range minuten {
				e.ok(e.PlaybackProgress(t.Context(), id, dto.PlaybackProgressInfo{ItemId: matrix, PositionTicks: dto.P(5 * sekunde), IsPaused: pause}))
				time.Sleep(time.Minute)
				synctest.Wait()
			}
		}
		melde(5, false)
		melde(3, true)
		h.leer(dto.SessionMessageTypePlaystate)
		melde(2, true)
		var p dto.PlaystateRequest
		h.naechste(dto.SessionMessageTypePlaystate).lies(t, &p)
		if p.Command != dto.PlaystateCommandStop || dto.V(p.SeekPositionTicks) != 5*sekunde || p.ControllingUserId != e.admin.ID.String() {
			t.Errorf("%+v", p)
		}
	})
}

func TestPlaybackReports(t *testing.T) {
	t.Parallel()
	e := neu(t, func(k *dto.ServerConfiguration) { k.MinResumeDurationSeconds = 10 })
	ctx := t.Context()
	e.will(e.PlaybackStart(ctx, "gibt es nicht", dto.PlaybackStartInfo{ItemId: matrix}), ErrNotFound)
	e.will(e.PlaybackStopped(ctx, "gibt es nicht", dto.PlaybackStopInfo{ItemId: matrix}), ErrNotFound)
	e.ok(e.PlaybackProgress(ctx, "gibt es nicht", dto.PlaybackProgressInfo{ItemId: matrix}))

	id := e.sitzung("tv", e.admin)
	e.ok(e.PlaybackStart(ctx, id, dto.PlaybackStartInfo{ItemId: matrix, PlayMethod: dto.PlayMethodDirectPlay}))
	s, _ := e.Get(id)
	if s.NowPlayingItem == nil || s.NowPlayingItem.Name != "Matrix" || len(s.NowPlayingItem.MediaStreams) == 0 || s.PlayState.MediaSourceId != matrix.String() || dto.V(s.PlayState.PlayMethod) != dto.PlayMethodDirectPlay {
		t.Fatalf("%+v", s)
	}
	d := e.stand(e.admin, matrix)
	if d.PlayCount != 1 || d.Played || d.LastPlayedDate.IsZero() {
		t.Errorf("Start: %+v", d)
	}
	e.ok(e.PlaybackProgress(ctx, id, dto.PlaybackProgressInfo{ItemId: matrix, PositionTicks: dto.P(30 * sekunde), AudioStreamIndex: dto.P(1), SubtitleStreamIndex: dto.P(-1), IsPaused: true}))
	if d = e.stand(e.admin, matrix); d.PlaybackPositionTicks != 30*sekunde || dto.V(d.AudioStreamIndex) != 1 || dto.V(d.SubtitleStreamIndex) != -1 || d.Played {
		t.Errorf("Mitte: %+v", d)
	}
	e.ok(e.PlaybackStopped(ctx, id, dto.PlaybackStopInfo{ItemId: matrix, PositionTicks: dto.P(59 * sekunde), NowPlayingQueue: []dto.QueueItem{{Id: matrix}}}))
	if d = e.stand(e.admin, matrix); d.PlaybackPositionTicks != 0 || !d.Played || d.PlayCount != 1 {
		t.Errorf("Ende: %+v", d)
	}
	if l := e.stopps(); len(l) != 1 || !l[0].PlayedToCompletion || l[0].Session.NowPlayingItem == nil {
		t.Errorf("%+v", l)
	}
	if s, _ = e.Get(id); s.NowPlayingItem != nil || s.PlayState.PositionTicks != nil || len(s.NowPlayingQueue) != 1 {
		t.Errorf("%+v", s)
	}
	e.will(e.PlaybackStopped(ctx, id, dto.PlaybackStopInfo{ItemId: matrix, PositionTicks: dto.P[int64](-1)}), ErrInvalid)
	// Unbekanntes wird vermerkt, aber nicht gespeichert.
	e.ok(e.PlaybackStart(ctx, id, dto.PlaybackStartInfo{ItemId: dto.NewID()}))
	if s, _ = e.Get(id); s.NowPlayingItem != nil || s.PlayState.MediaSourceId == "" {
		t.Errorf("%+v", s)
	}
}

// Ein anderes Gerät übernimmt die laufende Wiedergabe samt ihrer Warteschlange: Sie muss vom Beginn an zu sehen sein und mit dem Ende verschwinden.
func TestRunningQueue(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	ctx, id := t.Context(), e.sitzung("tv", e.admin)
	laenge := func(wann string, soll int) {
		t.Helper()
		if s, _ := e.Get(id); len(s.NowPlayingQueue) != soll {
			t.Errorf("%s: %d Titel statt %d", wann, len(s.NowPlayingQueue), soll)
		}
	}
	liste := []dto.QueueItem{{Id: matrix}, {Id: dto.NewID()}}
	e.ok(e.PlaybackStart(ctx, id, dto.PlaybackStartInfo{ItemId: matrix, NowPlayingQueue: liste}))
	laenge("Beginn", 2)
	e.ok(e.PlaybackProgress(ctx, id, dto.PlaybackProgressInfo{ItemId: matrix}))
	laenge("Stand ohne Warteschlange", 2)
	e.ok(e.PlaybackProgress(ctx, id, dto.PlaybackProgressInfo{ItemId: matrix, NowPlayingQueue: make([]dto.QueueItem, maxQueue+1)}))
	laenge("zu lang", maxQueue)
	if n, _ := e.nowPlayingFor(id); len(n.Queue) != 0 {
		t.Errorf("SyncPlay bekommt %d Titel", len(n.Queue))
	}
	e.ok(e.PlaybackStopped(ctx, id, dto.PlaybackStopInfo{ItemId: matrix}))
	laenge("Ende", 0)
}

func TestStreamSelections(t *testing.T) {
	t.Parallel()
	e := neu(t, func(k *dto.ServerConfiguration) { k.MinResumeDurationSeconds = 10 })
	id := e.sitzung("tv", e.admin)
	i := dto.PlaybackProgressInfo{ItemId: matrix, PositionTicks: dto.P(30 * sekunde), AudioStreamIndex: dto.P(2), IsPaused: true}
	e.ok(e.PlaybackProgress(t.Context(), id, i))
	if d := e.stand(e.admin, matrix); dto.V(d.AudioStreamIndex) != 2 {
		t.Fatalf("%+v", d)
	}
	_, err := e.Store.UpdateUser(t.Context(), e.admin.ID, func(u *store.User) error { u.Config.RememberAudioSelections = false; return nil })
	e.ok(err)
	e.ok(e.PlaybackProgress(t.Context(), id, i))
	if d := e.stand(e.admin, matrix); d.AudioStreamIndex != nil || d.PlaybackPositionTicks != 30*sekunde {
		t.Errorf("Auswahl bleibt gespeichert: %+v", d)
	}
}

// Der Stand gilt für die Fassung, die läuft; gesehen sind danach alle.
func TestVersionsShareWatched(t *testing.T) {
	t.Parallel()
	e := neu(t, func(k *dto.ServerConfiguration) { k.MinResumeDurationSeconds = 10 })
	id := e.sitzung("tv", e.admin)
	i := dto.PlaybackProgressInfo{ItemId: inception, MediaSourceId: inception2.String(), PositionTicks: dto.P(20 * sekunde), IsPaused: true}
	e.ok(e.PlaybackProgress(t.Context(), id, i))
	if a, b := e.stand(e.admin, inception), e.stand(e.admin, inception2); a.PlaybackPositionTicks != 0 || b.PlaybackPositionTicks != 20*sekunde {
		t.Errorf("%+v %+v", a, b)
	}
	e.ok(e.PlaybackStopped(t.Context(), id, dto.PlaybackStopInfo{ItemId: inception, MediaSourceId: inception2.String()}))
	if a, b := e.stand(e.admin, inception), e.stand(e.admin, inception2); !a.Played || !b.Played || b.PlaybackPositionTicks != 0 {
		t.Errorf("%+v %+v", a, b)
	}
	e.ok(e.MarkUnplayed(t.Context(), e.admin, e.eintrag(inception)))
	if a, b := e.stand(e.admin, inception), e.stand(e.admin, inception2); a.Played || b.Played || b.PlayCount != 0 {
		t.Errorf("%+v %+v", a, b)
	}
}

// RewatchPlayStateTests: Ein erneut angefangener Titel zählt erst ab der Schwelle zum Fortsetzen als wieder gesehen.
func TestRewatch(t *testing.T) {
	t.Parallel()
	e := neu(t, func(k *dto.ServerConfiguration) { k.MinResumeDurationSeconds = 10 })
	alt := dto.At(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	id := e.sitzung("tv", e.admin)
	for pos, neu := range map[int64]bool{sekunde / 2: false, 10 * sekunde: true} {
		e.ok(e.SaveUserData(t.Context(), e.admin, e.eintrag(folge1x01), dto.UpdateUserItemDataDto{Played: dto.P(true), LastPlayedDate: &alt}))
		e.ok(e.PlaybackStart(t.Context(), id, dto.PlaybackStartInfo{ItemId: folge1x01}))
		if d := e.stand(e.admin, folge1x01); !d.LastPlayedDate.Equal(alt.Time) {
			t.Errorf("Start ändert das Datum: %v", d.LastPlayedDate)
		}
		e.ok(e.PlaybackStopped(t.Context(), id, dto.PlaybackStopInfo{ItemId: folge1x01, PositionTicks: &pos}))
		if d := e.stand(e.admin, folge1x01); !d.Played || d.LastPlayedDate.After(alt.Time) != neu {
			t.Errorf("Stelle %d: %+v", pos, d)
		}
	}
	e.ok(e.SaveUserData(t.Context(), e.admin, e.eintrag(folge1x01), dto.UpdateUserItemDataDto{Played: dto.P(false), LastPlayedDate: &alt}))
	e.ok(e.PlaybackStart(t.Context(), id, dto.PlaybackStartInfo{ItemId: folge1x01}))
	if d := e.stand(e.admin, folge1x01); !d.LastPlayedDate.After(alt.Time) {
		t.Error("Beginn eines ungesehenen Titels zählt nicht")
	}
}

func TestAdditionalUserWatchesAlong(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	anna := e.benutzer("anna", nil)
	id := e.sitzung("tv", e.admin)
	e.ok(e.AddUser(t.Context(), id, id, anna.ID))
	e.ok(e.PlaybackStopped(t.Context(), id, dto.PlaybackStopInfo{ItemId: matrix}))
	if !e.stand(anna, matrix).Played || !e.stand(e.admin, matrix).Played {
		t.Error("nicht für beide gesehen")
	}
	e.ok(e.RemoveUser(t.Context(), id, id, anna.ID))
	if s, _ := e.Get(id); len(s.AdditionalUsers) != 0 {
		t.Error("Benutzer nicht entfernt")
	}
}

// Wer einen Titel nicht sehen darf, bekommt über die Sitzung keine Einzelheiten.
func TestHiddenItemIsNotDescribed(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	u := e.benutzer("kind", func(u *store.User) { u.Policy.EnableAllFolders, u.Policy.EnabledFolders = false, []dto.ID{serien} })
	id := e.sitzung("tv", u)
	e.ok(e.PlaybackStart(t.Context(), id, dto.PlaybackStartInfo{ItemId: matrix}))
	if s, _ := e.Get(id); s.NowPlayingItem != nil {
		t.Errorf("%+v", s.NowPlayingItem)
	}
	e.will(e.ReportViewing(t.Context(), id, id, matrix), ErrNotFound)
	e.ok(e.ReportViewing(t.Context(), id, id, folge1x01))
	if s, _ := e.Get(id); s.NowViewingItem == nil || s.NowViewingItem.Id != folge1x01 {
		t.Error("NowViewingItem fehlt")
	}
}

func TestLiveStreams(t *testing.T) {
	t.Parallel()
	var zu []string
	e := neu(t, nil, func(d *Deps) { d.CloseLiveStream = func(id string) { zu = append(zu, id) } })
	a, b := e.sitzung("a", e.admin), e.sitzung("b", e.admin)
	for _, id := range []string{a, b} {
		e.ok(e.PlaybackStart(t.Context(), id, dto.PlaybackStartInfo{ItemId: matrix, LiveStreamId: "live", PlaySessionId: "p" + id}))
	}
	e.ok(e.PlaybackStopped(t.Context(), a, dto.PlaybackStopInfo{ItemId: matrix, LiveStreamId: "live"}))
	e.EndSession(b) // ohne Stopp
	if !slices.Equal(zu, []string{"live", "live"}) || len(e.live) != 0 {
		t.Errorf("%v %v", zu, e.live)
	}
}

// Ein Sender wird frei, auch wenn der Client das Ende nicht, ohne Kennung oder zu spät meldet. Was jemand noch benutzt, bleibt offen.
func TestLiveStreamSwitch(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		var zu []string
		offen := map[string]bool{"A": true, "B": true}
		e := neu(t, nil, func(d *Deps) {
			d.CloseLiveStream = func(id string) { zu = append(zu, id) }
			d.LiveStreamOpen = func(id string) bool { return offen[id] }
		})
		ctx := t.Context()
		a, b := e.sitzung("a", e.admin), e.sitzung("b", e.admin)
		start := func(id string, item dto.ID, live string) {
			e.ok(e.PlaybackStart(ctx, id, dto.PlaybackStartInfo{ItemId: item, LiveStreamId: live, PlaySessionId: "p" + id + live}))
		}
		pruefe := func(was string, soll ...string) {
			t.Helper()
			if !slices.Equal(zu, soll) {
				t.Errorf("%s: geschlossen %v, erwartet %v", was, zu, soll)
			}
		}
		start(a, matrix, "A")
		start(b, matrix, "A")
		e.ForgetLive("A", "fremd")
		start(a, inception, "B")
		pruefe("Senderwechsel ohne Ende", "A")
		e.ok(e.PlaybackProgress(ctx, a, dto.PlaybackProgressInfo{ItemId: inception}))
		pruefe("Meldung ohne Kennung", "A")
		offen["A"] = false
		e.ok(e.PlaybackProgress(ctx, a, dto.PlaybackProgressInfo{ItemId: matrix, LiveStreamId: "A"}))
		e.ok(e.PlaybackStopped(ctx, a, dto.PlaybackStopInfo{ItemId: matrix, LiveStreamId: "A"}))
		pruefe("verspätete Meldungen", "A")
		if !e.UsesLive("A") || !e.UsesLive("B") {
			t.Error("ein benutzter Sender gilt als frei")
		}
		e.ok(e.PlaybackProgress(ctx, a, dto.PlaybackProgressInfo{ItemId: inception, LiveStreamId: "B"}))
		e.ok(e.PlaybackStopped(ctx, a, dto.PlaybackStopInfo{ItemId: inception}))
		pruefe("Ende ohne Kennung", "A", "B")
		start(a, inception, "B")
		e.ok(e.PlaybackStopped(ctx, a, dto.PlaybackStopInfo{ItemId: matrix, LiveStreamId: "A"}))
		for range 3 {
			e.ok(e.PlaybackProgress(ctx, b, dto.PlaybackProgressInfo{ItemId: matrix, LiveStreamId: "A"}))
			time.Sleep(idleCheck - time.Second)
			synctest.Wait()
		}
		pruefe("danach verstummt", "A", "B", "B")
		for n := range 100 {
			e.ok(e.PlaybackProgress(ctx, a, dto.PlaybackProgressInfo{ItemId: matrix, LiveStreamId: strconv.Itoa(n)}))
		}
		start(a, inception, "B")
		e.ForgetLive("B", a) // der Client hat den Strom selbst geschlossen
		e.ok(e.PlaybackProgress(ctx, a, dto.PlaybackProgressInfo{ItemId: matrix}))
		if len(e.live) != 1 {
			t.Errorf("unbekannte Ströme gemerkt: %d", len(e.live))
		}
		e.Store.DB.Close()
		if err := e.PlaybackStopped(ctx, b, dto.PlaybackStopInfo{ItemId: matrix, LiveStreamId: "A"}); err == nil {
			t.Error("kein Fehler")
		}
		pruefe("Fehler beim Speichern", "A", "B", "B", "A")
		if len(e.live) != 0 {
			t.Error(e.live)
		}
	})
}

// Endet eine Sitzung mitten in der Wiedergabe, endet auch diese, und zwar genau einmal. Reißt nur die Verbindung ab, darf sich der Client erst wieder melden.
func TestSessionEndStopsPlayback(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		e := neu(t, func(k *dto.ServerConfiguration) { k.MinResumeDurationSeconds = 10 })
		ctx := t.Context()
		id, handy := e.sitzung("tv", e.admin), e.sitzung("handy", e.admin)
		melde := func(id string, pos int64) {
			t.Helper()
			e.ok(e.PlaybackProgress(ctx, id, dto.PlaybackProgressInfo{ItemId: matrix, PositionTicks: dto.P(pos * sekunde), PlaySessionId: "p"}))
		}
		pruefe := func(was string, n int, pos int64) {
			t.Helper()
			l := e.stopps()
			if len(l) != n || l[n-1].Item == nil || l[n-1].Session.NowPlayingItem == nil || l[n-1].Session.Id != id || dto.V(l[n-1].PositionTicks) != pos*sekunde {
				t.Fatalf("%s: %d Enden, erwartet %d: %+v", was, len(l), n, l)
			}
		}
		melde(id, 30)
		e.EndSession(id)
		pruefe("beendet", 1, 30)
		if l := e.stopps(); l[0].PlaySessionID != "p" || len(l[0].Users) != 1 || l[0].PlayedToCompletion {
			t.Errorf("%+v", l[0])
		}
		e.will(e.PlaybackStopped(ctx, id, dto.PlaybackStopInfo{ItemId: matrix}), ErrNotFound)

		reisst := func() { e.end(e.find(id), true) }
		e.sitzung("tv", e.admin)
		melde(id, 31)
		reisst()
		e.sitzung("tv", e.admin)
		melde(id, 32)
		reisst()
		e.sitzung("tv", e.admin)
		e.ok(e.PlaybackStopped(ctx, id, dto.PlaybackStopInfo{ItemId: matrix, PositionTicks: dto.P(33 * sekunde)}))
		time.Sleep(3 * idleCheck)
		synctest.Wait()
		pruefe("nach Abrissen selbst beendet", 2, 33)

		melde(id, 34)
		reisst()
		melde(handy, 40)
		e.ok(e.PlaybackStopped(ctx, handy, dto.PlaybackStopInfo{ItemId: matrix, PositionTicks: dto.P(40 * sekunde)}))
		time.Sleep(3 * idleCheck)
		synctest.Wait()
		if n := len(e.stopps()); n != 4 {
			t.Fatalf("%d Enden", n)
		}
		pruefe("verschwunden", 4, 34)
		if d := e.stand(e.admin, matrix); d.PlaybackPositionTicks != 40*sekunde || d.Played {
			t.Errorf("der Stand vom Handy ist überschrieben: %+v", d)
		}
		if len(e.lost) != 0 || e.idle != nil {
			t.Error("Prüfung läuft weiter")
		}

		anna := e.benutzer("anna", nil)
		id = e.sitzung("tv", anna)
		melde(id, 35)
		e.ok(e.Store.DeleteUser(ctx, anna.ID))
		e.Bus.Publish(event.UserChanged{User: anna, Deleted: true})
		pruefe("Benutzer gelöscht", 5, 35)
	})
}

func TestTranscodingInfo(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	anna := e.benutzer("anna", nil)
	id := e.sitzung("tv", anna)
	i := &dto.TranscodingInfo{HardwareAccelerationType: dto.P(dto.HardwareAccelerationTypeVaapi), VideoCodec: "h264"}
	e.ReportTranscoding("TV", i)
	sieht := func(u *store.User) *dto.TranscodingInfo {
		l, err := e.Sessions(t.Context(), Filter{User: u, DeviceID: "tv"})
		e.ok(err)
		return l[0].TranscodingInfo
	}
	if a, b := sieht(e.admin), sieht(anna); dto.V(a.HardwareAccelerationType) != dto.HardwareAccelerationTypeVaapi || dto.V(b.HardwareAccelerationType) != dto.HardwareAccelerationTypeNone || b.VideoCodec != "h264" {
		t.Errorf("%+v %+v", a, b)
	}
	e.ok(e.PlaybackStart(t.Context(), id, dto.PlaybackStartInfo{ItemId: matrix, PlayMethod: dto.PlayMethodDirectPlay}))
	if s, _ := e.Get(id); s.TranscodingInfo != nil {
		t.Error("bleibt nach DirectPlay stehen")
	}
}

// Meldungen, die der Client nicht mehr abwartet, werden trotzdem gespeichert.
func TestReportSurvivesDisconnect(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	id := e.sitzung("tv", e.admin)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	e.ok(e.PlaybackStopped(ctx, id, dto.PlaybackStopInfo{ItemId: matrix}))
	if !e.stand(e.admin, matrix).Played {
		t.Error("nicht gespeichert")
	}
}

func TestUpdatePlayState(t *testing.T) {
	t.Parallel()
	k := &dto.ServerConfiguration{MinResumePct: 5, MaxResumePct: 90, MinResumeDurationSeconds: 300, MinAudiobookResume: 5, MaxAudiobookResume: 5}
	const minute = 60 * sekunde
	film := func(minuten int64) *store.Item {
		return &store.Item{Kind: dto.BaseItemKindMovie, RunTimeTicks: dto.P(minuten * minute)}
	}
	buch := &store.Item{Kind: dto.BaseItemKindAudioBook, RunTimeTicks: dto.P(600 * minute)}
	lied := &store.Item{Kind: dto.BaseItemKindAudio, RunTimeTicks: dto.P(100 * minute)}
	trailer := film(100)
	trailer.ExtraType = dto.P(dto.ExtraTypeTrailer)
	for name, x := range map[string]struct {
		i           *store.Item
		pos, danach int64
		fertig      bool
	}{
		"Anfang":             {film(100), 4 * minute, 0, false},
		"genau 5 %":          {film(100), 5 * minute, 5 * minute, false},
		"Mitte":              {film(100), 50 * minute, 50 * minute, false},
		"genau 90 %":         {film(100), 90 * minute, 90 * minute, false},
		"Ende":               {film(100), 91 * minute, 0, true},
		"hinter dem Ende":    {film(100), 1 << 62, 0, true},
		"zu kurz":            {film(4), 2 * minute, 0, true},
		"ohne Dauer":         {&store.Item{Kind: dto.BaseItemKindMovie}, minute, 0, true},
		"Stelle null":        {film(100), 0, 0, false},
		"Hörbuch Anfang":     {buch, 4 * minute, 0, false},
		"Hörbuch 1 %":        {buch, 6 * minute, 6 * minute, false},
		"Hörbuch 98 %":       {buch, 590 * minute, 590 * minute, false},
		"Hörbuch Ende":       {buch, 596 * minute, 0, true},
		"Musik":              {lied, 50 * minute, 0, false},
		"Trailer":            {trailer, 50 * minute, 0, false},
		"Buch ohne Dauer":    {&store.Item{Kind: dto.BaseItemKindBook}, minute, 0, true},
		"kann nicht gesehen": {&store.Item{Kind: dto.BaseItemKindPhoto}, minute, 0, true},
	} {
		d := &store.UserData{}
		if f := updatePlayState(k, x.i, d, x.pos); f != x.fertig || d.PlaybackPositionTicks != x.danach || d.Played != (x.fertig && x.i.Kind != dto.BaseItemKindPhoto) {
			t.Errorf("%s: %v %+v", name, f, d)
		}
	}
}

func TestMarkFolders(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	datum := dto.At(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	gesehen := func(soll int) {
		t.Helper()
		f := store.NewQuery(e.admin)
		f.IncludeTypes, f.AncestorIDs = []store.Kind{dto.BaseItemKindEpisode}, []dto.ID{breaking}
		l, _, err := e.Store.Find(t.Context(), f, store.Load{Providers: true})
		e.ok(err)
		n := 0
		for _, i := range l {
			if d := e.stand(e.admin, i.ID); d.Played {
				n++
			}
		}
		if n != soll {
			t.Errorf("%d von %d Folgen gesehen, erwartet %d", n, len(l), soll)
		}
	}
	e.ok(e.MarkPlayed(t.Context(), e.admin, e.eintrag(specials), &datum))
	gesehen(1)
	e.ok(e.MarkPlayed(t.Context(), e.admin, e.eintrag(breaking), &datum))
	gesehen(6)
	if d := e.stand(e.admin, folge1x01); d.PlayCount != 1 || !d.LastPlayedDate.Equal(datum.Time) {
		t.Errorf("%+v", d)
	}
	e.ok(e.MarkPlayed(t.Context(), e.admin, e.eintrag(folge1x01), nil))
	e.ok(e.MarkPlayed(t.Context(), e.admin, e.eintrag(folge1x01), &datum))
	if d := e.stand(e.admin, folge1x01); d.PlayCount != 2 {
		t.Errorf("%+v", d)
	}
	e.ok(e.MarkUnplayed(t.Context(), e.admin, e.eintrag(serien)))
	gesehen(0)
}

func TestRatings(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	i := e.eintrag(matrix)
	e.ok(e.SetFavorite(t.Context(), e.admin, i, true))
	e.ok(e.SetLikes(t.Context(), e.admin, i, dto.P(true)))
	if d := e.stand(e.admin, matrix); !d.IsFavorite || dto.V(d.Rating) != 10 || !dto.V(d.Likes) {
		t.Errorf("%+v", d)
	}
	e.ok(e.SaveUserData(t.Context(), e.admin, i, dto.UpdateUserItemDataDto{Likes: dto.P(true), Rating: dto.P(3.0), PlayCount: dto.P(7)}))
	if d := e.stand(e.admin, matrix); dto.V(d.Rating) != 3 || d.Likes == nil || *d.Likes || d.PlayCount != 7 || !d.IsFavorite {
		t.Errorf("%+v", d)
	}
	e.ok(e.SetLikes(t.Context(), e.admin, i, nil))
	if d := e.stand(e.admin, matrix); d.Rating != nil || d.Likes != nil {
		t.Errorf("%+v", d)
	}
}

func TestPlaybackEvents(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	id := e.sitzung("tv", e.admin)
	e.ok(e.PlaybackStart(t.Context(), id, dto.PlaybackStartInfo{ItemId: lied1, PlaySessionId: "p"}))
	e.mu.Lock()
	defer e.mu.Unlock()
	p, ok := e.ev[len(e.ev)-1].(event.Playback)
	if !ok || p.Kind != event.PlaybackStarted || p.Item == nil || p.Item.ID != lied1 || len(p.Users) != 1 || p.PlaySessionID != "p" || p.Session.Id != id {
		t.Errorf("%+v", p)
	}
}
