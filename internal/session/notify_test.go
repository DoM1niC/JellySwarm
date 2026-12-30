package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

func ordner() *store.Item {
	return &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindFolder, IsFolder: true}
}

// LibraryChangedNotifierTests: Das Zeitfenster beginnt mit der ersten Änderung und verschiebt sich nicht; ein voller Stapel wartet nicht darauf.
func TestLibraryChangesAreBatched(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		e := neu(t, func(k *dto.ServerConfiguration) { k.LibraryUpdateDuration = 30 })
		h := e.horche(e.sitzung("tv", e.admin), e.admin)
		zahl := func() int {
			var i dto.LibraryUpdateInfo
			h.naechste(dto.SessionMessageTypeLibraryChanged).lies(t, &i)
			return len(i.ItemsUpdated)
		}
		for range 35 {
			e.Bus.Publish(event.ItemsChanged{Updated: []*store.Item{ordner()}})
			time.Sleep(time.Second)
			synctest.Wait()
		}
		if n := zahl(); n != 30 && n != 31 {
			t.Errorf("%d Änderungen im ersten Fenster", n)
		}
		time.Sleep(30 * time.Second)
		synctest.Wait()
		zahl()
		start := time.Now()
		for range maxBatch {
			e.Bus.Publish(event.ItemsChanged{Updated: []*store.Item{ordner()}})
		}
		synctest.Wait()
		if n := zahl(); n != maxBatch || time.Since(start) != 0 {
			t.Errorf("%d nach %v", n, time.Since(start))
		}
	})
}

func TestLibraryChanged(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		e := neu(t, nil)
		kind := e.benutzer("kind", func(u *store.User) { u.Policy.EnableAllFolders, u.Policy.EnabledFolders = false, []dto.ID{serien} })
		ha, hk := e.horche(e.sitzung("a", e.admin), e.admin), e.horche(e.sitzung("k", kind), kind)
		weg := &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindMovie, Path: "/x.mkv", ParentID: filmordner}
		genre := &store.Item{ID: dto.NewID(), Kind: dto.BaseItemKindGenre}
		m, f := e.eintrag(matrix), e.eintrag(folge1x01)
		e.Bus.Publish(event.ItemsChanged{Added: []*store.Item{m, genre}, Updated: []*store.Item{m, f}, Removed: []*store.Item{weg}})
		time.Sleep(time.Minute)
		synctest.Wait()
		var a, k dto.LibraryUpdateInfo
		ha.naechste(dto.SessionMessageTypeLibraryChanged).lies(t, &a)
		hk.naechste(dto.SessionMessageTypeLibraryChanged).lies(t, &k)
		if !slices.Equal(a.ItemsAdded, []string{matrix.String()}) || !slices.Equal(a.ItemsUpdated, []string{folge1x01.String()}) || !slices.Equal(a.ItemsRemoved, []string{weg.ID.String()}) ||
			!slices.Equal(a.FoldersAddedTo, []string{filmordner.String()}) || !slices.Equal(a.FoldersRemovedFrom, []string{filmordner.String()}) || len(a.CollectionFolders) != 4 {
			t.Errorf("Admin: %+v", a)
		}
		if len(k.ItemsAdded) != 0 || !slices.Equal(k.ItemsUpdated, []string{folge1x01.String()}) || len(k.FoldersAddedTo) != 0 || !slices.Equal(k.CollectionFolders, []string{serien.String()}) {
			t.Errorf("Kind: %+v", k)
		}
	})
}

// UserDataChangeNotifierTests
func TestUserDataChangesAreBatched(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		e := neu(t, nil)
		h := e.horche(e.sitzung("tv", e.admin), e.admin)
		start := time.Now()
		for range 10 { // hört nie auf, kommt aber trotzdem an
			e.ok(e.SetFavorite(t.Context(), e.admin, e.eintrag(matrix), true))
			time.Sleep(100 * time.Millisecond)
		}
		synctest.Wait()
		var i dto.UserDataChangeInfo
		h.naechste(dto.SessionMessageTypeUserDataChanged).lies(t, &i)
		ids := []dto.ID{}
		for _, d := range i.UserDataList {
			ids = append(ids, d.ItemId)
		}
		if i.UserId != e.admin.ID || len(ids) != 2 || !slices.Contains(ids, matrix) || !slices.Contains(ids, filmordner) {
			t.Errorf("%+v", i)
		}
		time.Sleep(time.Second)
		h.leer("")
		start = time.Now()
		for range maxBatch {
			e.Bus.Publish(event.UserDataSaved{User: e.admin.ID, Item: ordner(), Reason: event.SaveTogglePlayed})
		}
		synctest.Wait()
		h.naechste(dto.SessionMessageTypeUserDataChanged)
		if time.Since(start) != 0 {
			t.Error("voller Stapel wartet auf das Fenster")
		}
		e.Bus.Publish(event.UserDataSaved{User: e.admin.ID, Item: ordner(), Reason: event.SavePlaybackProgress})
		time.Sleep(time.Second)
		synctest.Wait()
		h.leer(dto.SessionMessageTypeUserDataChanged)
	})
}

func TestRefreshProgress(t *testing.T) {
	t.Parallel()
	blase(t, func(t *testing.T) {
		e := neu(t, nil)
		h := e.horche(e.sitzung("tv", e.admin), e.admin)
		f := e.eintrag(filmordner)
		stand := func(ps ...float64) (l []string) {
			for _, p := range ps {
				e.Bus.Publish(event.RefreshProgress{Item: f, Percent: p})
			}
			synctest.Wait()
			for len(h.c.out) > 0 {
				var m map[string]string
				h.naechste(dto.SessionMessageTypeRefreshProgress).lies(t, &m)
				l = append(l, m["ItemId"]+" "+m["Progress"])
			}
			return l
		}
		h.leer("")
		// 12.5 kommt zu schnell nach 0 und entfällt.
		soll := []string{filmordner.String() + " 0", filme.String() + " 0"}
		if l := stand(0, 12.5); !slices.Equal(l, soll) {
			t.Errorf("%v", l)
		}
		time.Sleep(2 * time.Second)
		if l := stand(42.5); !slices.Equal(l, []string{filmordner.String() + " 42.5", filme.String() + " 42.5"}) {
			t.Errorf("%v", l)
		}
		if l := stand(-1); !slices.Equal(l, []string{filmordner.String() + " 100", filme.String() + " 0"}) {
			t.Errorf("%v", l)
		}
		f = e.eintrag(matrix)
		if l := stand(50); l != nil {
			t.Errorf("Film: %v", l)
		}
	})
}

func TestUserDeleted(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	u := e.benutzer("anna", nil)
	id := e.sitzung("tv", u)
	h := e.horche(id, u)
	e.Bus.Publish(event.UserChanged{User: u, Deleted: true})
	var s string
	if h.naechste(dto.SessionMessageTypeUserDeleted).lies(t, &s); s != u.ID.String() {
		t.Error(s)
	}
	<-h.c.done
	if _, da := e.Get(id); da {
		t.Error("Sitzung lebt noch")
	}
}

func TestActivityLog(t *testing.T) {
	t.Parallel()
	e := neu(t, func(k *dto.ServerConfiguration) { k.UICulture = "de" })
	jetzt := dto.Now()
	id := e.sitzung("tv", e.admin)
	e.ok(e.PlaybackStart(t.Context(), id, dto.PlaybackStartInfo{ItemId: matrix}))
	e.ok(e.PlaybackStopped(t.Context(), id, dto.PlaybackStopInfo{ItemId: matrix}))
	e.EndSession(id)
	e.Bus.Publish(event.Login{User: e.admin, Name: "admin", Remote: "1.2.3.4", OK: true})
	e.Bus.Publish(event.Login{Name: strings.Repeat("x", 500), Remote: "1.2.3.4"})
	e.Bus.Publish(event.UserChanged{User: e.admin, Created: true})
	e.Bus.Publish(event.UserChanged{User: e.admin, Password: true})
	e.Bus.Publish(event.UserChanged{User: e.admin, Lockout: true})
	e.Bus.Publish(event.TaskDone{Task: dto.TaskInfo{Name: "Aufgabe"}, Result: dto.TaskResult{Status: dto.TaskCompletionStatusFailed, ErrorMessage: "kaputt", LongErrorMessage: "sehr", StartTimeUtc: jetzt, EndTimeUtc: dto.At(jetzt.Add(61 * time.Second))}})
	e.Bus.Publish(event.TaskDone{Task: dto.TaskInfo{Name: "Gut"}, Result: dto.TaskResult{Status: dto.TaskCompletionStatusCompleted}})
	e.Bus.Publish(event.SubtitleFailed{Item: e.eintrag(folge1x01), Provider: "Anbieter", Err: errors.New("weg")})
	fertig := make(chan struct{})
	e.later(func(context.Context) { close(fertig) })
	<-fertig
	l, _, err := e.Store.Activity(t.Context(), store.ActivityQuery{MinDate: jetzt})
	e.ok(err)
	var ist []string
	for _, x := range l {
		ist = append(ist, fmt.Sprint(x.Type, "|", x.Severity))
		switch x.Type {
		case "VideoPlayback":
			if !strings.Contains(x.Name, "Matrix") || !strings.Contains(x.Name, "Gerät tv") || x.ItemId != matrix.String() || x.UserId != e.admin.ID {
				t.Errorf("%+v", x)
			}
		case "AuthenticationFailed":
			if len(x.Name) > 400 || !strings.Contains(x.ShortOverview, "1.2.3.4") {
				t.Errorf("%+v", x)
			}
		case "TaskFailed":
			if x.Overview != "kaputt\nsehr" || !strings.Contains(x.ShortOverview, "1 minute and 1 second") {
				t.Errorf("%+v", x)
			}
		case "SubtitleDownloadFailure":
			if !strings.Contains(x.Name, "Breaking Bad - S1, Ep1 - Der Einstieg") || !strings.Contains(x.Name, "Anbieter") || x.ShortOverview != "weg" {
				t.Errorf("%+v", x)
			}
		}
	}
	slices.Sort(ist)
	soll := []string{"AuthenticationFailed|Error", "AuthenticationSucceeded|Information", "SessionEnded|Information", "SessionStarted|Information", "SubtitleDownloadFailure|Information", "TaskFailed|Error",
		"UserCreated|Information", "UserLockedOut|Error", "UserPasswordChanged|Information", "VideoPlayback|Information", "VideoPlaybackStopped|Information"}
	slices.Sort(soll)
	if !slices.Equal(ist, soll) {
		t.Errorf("%v", ist)
	}
}

func TestFriendly(t *testing.T) {
	t.Parallel()
	for d, soll := range map[time.Duration]string{0: "0 seconds", time.Second: "1 second", 90 * time.Second: "1 minute and 30 seconds", 2 * time.Hour: "2 hours", 400*24*time.Hour + time.Minute + 2*time.Second: "1 year, 1 month, 5 days, 1 minute and 2 seconds"} {
		if t0 := friendly(d); t0 != soll {
			t.Errorf("%v: %q", d, t0)
		}
	}
}

func TestSyncPlayWiring(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	kind := e.benutzer("kind", func(u *store.User) { u.Policy.EnableAllFolders, u.Policy.EnabledFolders = false, []dto.ID{serien} })
	for _, x := range []struct {
		u    *store.User
		ids  []dto.ID
		soll bool
	}{{e.admin, []dto.ID{matrix, folge1x01}, true}, {e.admin, []dto.ID{matrix, dto.NewID()}, false}, {kind, []dto.ID{folge1x01, folge1x02, folge1x01}, true}, {kind, []dto.ID{folge1x01, matrix}, false}, {kind, nil, true}} {
		if ok := e.canAccess(t.Context(), x.u.ID, x.ids); ok != x.soll {
			t.Errorf("%s %v: %v", x.u.Name, x.ids, ok)
		}
	}
	id := e.sitzung("tv", e.admin)
	e.ok(e.PlaybackStart(t.Context(), id, dto.PlaybackStartInfo{ItemId: matrix, PositionTicks: dto.P[int64](5)}))
	if p, ok := e.nowPlayingFor(id); !ok || p.ItemID != matrix || p.RunTimeTicks != 60*sekunde || p.PositionTicks < 5 {
		t.Errorf("%+v", p)
	}
}
