package session

import (
	"slices"
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// SessionManagerTests: Fremde Sitzungen steuert nur, wer das Recht dazu hat.
func TestRemoteControlRights(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	ctx := t.Context()
	anna, ben := e.benutzer("anna", func(u *store.User) { u.Policy.EnableRemoteControlOfOtherUsers = false }), e.benutzer("ben", func(u *store.User) { u.Policy.EnableRemoteControlOfOtherUsers = true })
	a, b, d, frei := e.sitzung("a", anna), e.sitzung("b", ben), e.sitzung("d", e.admin), e.sitzung("frei", nil)
	m := dto.MessageCommand{Text: "Hallo"}
	e.will(e.SendMessage(ctx, a, b, m), ErrForbidden)
	e.ok(e.SendMessage(ctx, b, a, m))
	e.ok(e.SendMessage(ctx, a, e.sitzung("a2", anna), m))
	e.ok(e.SendMessage(ctx, a, frei, m))
	e.ok(e.SendMessage(ctx, frei, a, m))
	e.ok(e.SendMessage(ctx, "", a, m))
	e.will(e.SendMessage(ctx, a, "gibt es nicht", m), ErrNotFound)
	e.will(e.SendMessage(ctx, "gibt es nicht", a, m), ErrNotFound)
	e.will(e.ReportCapabilities(ctx, a, b, &dto.ClientCapabilitiesDto{}), ErrForbidden)
	e.will(e.ReportViewing(ctx, a, b, matrix), ErrForbidden)

	e.will(e.AddUser(ctx, a, a, ben.ID), ErrForbidden) // andere hinzufügen dürfen nur Administratoren
	e.will(e.AddUser(ctx, a, b, anna.ID), ErrForbidden)
	e.ok(e.AddUser(ctx, b, a, ben.ID)) // sich selbst schon
	e.ok(e.AddUser(ctx, d, a, e.admin.ID))
	e.ok(e.AddUser(ctx, d, a, e.admin.ID))
	e.will(e.AddUser(ctx, d, a, anna.ID), ErrInvalid)
	e.will(e.AddUser(ctx, d, a, dto.NewID()), ErrInvalid)
	if s, _ := e.Get(a); len(s.AdditionalUsers) != 2 {
		t.Errorf("%+v", s.AdditionalUsers)
	}
	c := e.sitzung("c", e.benutzer("cora", func(u *store.User) { u.Policy.EnableRemoteControlOfOtherUsers = false }))
	e.will(e.RemoveUser(ctx, c, a, ben.ID), ErrForbidden)
	e.will(e.RemoveUser(ctx, d, a, anna.ID), ErrInvalid)
	e.ok(e.RemoveUser(ctx, d, a, ben.ID))
	e.ok(e.RemoveUser(ctx, d, a, ben.ID))
	if s, _ := e.Get(a); len(s.AdditionalUsers) != 1 {
		t.Errorf("%+v", s.AdditionalUsers)
	}
}

func TestCommands(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	ctx := t.Context()
	von, an := e.sitzung("von", e.admin), e.sitzung("an", e.admin)
	h := e.horche(an, e.admin)
	var g dto.GeneralCommand
	e.ok(e.SendMessage(ctx, von, an, dto.MessageCommand{Header: "H", Text: "T", TimeoutMs: dto.P[int64](5000)}))
	if h.naechste(dto.SessionMessageTypeGeneralCommand).lies(t, &g); g.Name != dto.GeneralCommandTypeDisplayMessage || g.Arguments["Header"] != "H" || g.Arguments["Text"] != "T" || g.Arguments["TimeoutMs"] != "5000" {
		t.Errorf("%+v", g)
	}
	e.ok(e.SendBrowse(ctx, von, an, dto.BaseItemKindMovie, "id", "Name"))
	if h.naechste(dto.SessionMessageTypeGeneralCommand).lies(t, &g); g.Name != dto.GeneralCommandTypeDisplayContent || g.Arguments["ItemType"] != "Movie" || g.Arguments["ItemId"] != "id" || g.Arguments["ItemName"] != "Name" {
		t.Errorf("%+v", g)
	}
	var p dto.PlaystateRequest
	e.ok(e.SendPlaystate(ctx, von, an, dto.PlaystateRequest{Command: dto.PlaystateCommandSeek, SeekPositionTicks: dto.P[int64](7), ControllingUserId: "jemand"}))
	if h.naechste(dto.SessionMessageTypePlaystate).lies(t, &p); p.Command != dto.PlaystateCommandSeek || dto.V(p.SeekPositionTicks) != 7 || p.ControllingUserId != e.admin.ID.String() {
		t.Errorf("%+v", p)
	}
}

func TestPlayCommand(t *testing.T) {
	t.Parallel()
	e := neu(t, nil, func(d *Deps) {})
	von, an := e.sitzung("von", e.admin), e.sitzung("an", e.admin)
	h := e.horche(an, e.admin)
	spiele := func(k dto.PlayCommand, ids ...dto.ID) dto.PlayRequest {
		t.Helper()
		e.ok(e.SendPlay(t.Context(), von, an, dto.PlayRequest{PlayCommand: k, ItemIds: ids}))
		var r dto.PlayRequest
		h.naechste(dto.SessionMessageTypePlay).lies(t, &r)
		return r
	}
	r := spiele(dto.PlayCommandPlayNow, dto.NewID(), matrix)
	if !slices.Equal(r.ItemIds, []dto.ID{matrix}) || r.ControllingUserId != e.admin.ID {
		t.Errorf("%+v", r)
	}
	if r = spiele(dto.PlayCommandPlayNext, album); len(r.ItemIds) != 4 || r.PlayCommand != dto.PlayCommandPlayNext || r.ItemIds[1] == album {
		t.Errorf("Album: %+v", r)
	}
	if r = spiele(dto.PlayCommandPlayShuffle, breaking); len(r.ItemIds) != 6 || r.PlayCommand != dto.PlayCommandPlayNow {
		t.Errorf("Serie: %+v", r)
	}
	if r = spiele(dto.PlayCommandPlayNow, filme); len(r.ItemIds) != 5 || !slices.Contains(r.ItemIds, fightClub) || slices.Contains(r.ItemIds, inception2) {
		t.Errorf("Bibliothek: %+v", r)
	}
	// PlayCommandQueueTests: Zu einem Genre gehören auch Künstler; abspielen lassen sich nur ihre Lieder.
	if r = spiele(dto.PlayCommandPlayNow, rock); len(r.ItemIds) == 0 || slices.Contains(r.ItemIds, kuenstler) || slices.Contains(r.ItemIds, album) || !slices.Contains(r.ItemIds, lied1) {
		t.Errorf("Genre: %+v", r)
	}
	if r = spiele(dto.PlayCommandPlayNow, kuenstler); len(r.ItemIds) != 4 {
		t.Errorf("Künstler: %+v", r)
	}
	// Eine einzelne Folge zieht die folgenden nach.
	if r = spiele(dto.PlayCommandPlayNow, folge1x02); len(r.ItemIds) != 4 || r.ItemIds[0] != folge1x02 || slices.Contains(r.ItemIds, folge1x01) {
		t.Errorf("Folge: %+v", r)
	}
	if r = spiele(dto.PlayCommandPlayInstantMix, lied1); len(r.ItemIds) != 1 || r.PlayCommand != dto.PlayCommandPlayNow {
		t.Errorf("Mix: %+v", r)
	}
}

func TestPlayCommandNeedsPlayback(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	u := e.benutzer("kind", func(u *store.User) { u.Policy.EnableMediaPlayback = false })
	an := e.sitzung("an", u)
	e.will(e.SendPlay(t.Context(), "", an, dto.PlayRequest{PlayCommand: dto.PlayCommandPlayNow, ItemIds: []dto.ID{matrix}}), ErrInvalid)
	// Ordner liefern nur, was der Benutzer der Zielsitzung sehen darf.
	u2 := e.benutzer("gast", func(u *store.User) { u.Policy.EnableAllFolders, u.Policy.EnabledFolders = false, []dto.ID{serien} })
	an = e.sitzung("an", u2)
	h := e.horche(an, u2)
	e.ok(e.SendPlay(t.Context(), "", an, dto.PlayRequest{PlayCommand: dto.PlayCommandPlayNow, ItemIds: []dto.ID{kuenstler}}))
	var r dto.PlayRequest
	if h.naechste(dto.SessionMessageTypePlay).lies(t, &r); len(r.ItemIds) != 0 {
		t.Errorf("%+v", r)
	}
}

func TestSessionFilter(t *testing.T) {
	t.Parallel()
	e := neu(t, nil)
	ctx := t.Context()
	anna := e.benutzer("anna", func(u *store.User) { u.Policy.EnableRemoteControlOfOtherUsers = false })
	a, b := e.sitzung("a", anna), e.sitzung("b", e.admin)
	e.ok(e.ReportCapabilities(ctx, a, a, &dto.ClientCapabilitiesDto{SupportsMediaControl: true, SupportsPersistentIdentifier: true}))
	e.ok(e.ReportCapabilities(ctx, b, b, &dto.ClientCapabilitiesDto{SupportsMediaControl: true, SupportsPersistentIdentifier: true}))
	e.horche(a, anna)
	e.horche(b, e.admin)
	sieht := func(f Filter) (ids []string) {
		t.Helper()
		l, err := e.Sessions(ctx, f)
		e.ok(err)
		for _, s := range l {
			ids = append(ids, s.Id)
		}
		return ids
	}
	if l := sieht(Filter{User: anna, ControllableBy: anna.ID}); !slices.Equal(l, []string{a}) {
		t.Error("Anna steuert", l)
	}
	if l := sieht(Filter{User: e.admin, ControllableBy: e.admin.ID}); len(l) != 2 {
		t.Error("Admin steuert", l)
	}
	if l := sieht(Filter{APIKey: true, DeviceID: "A"}); !slices.Equal(l, []string{a}) {
		t.Error("Gerät", l)
	}
	if l := sieht(Filter{APIKey: true, ControllableBy: dto.NewID()}); len(l) != 0 {
		t.Error("unbekannter Benutzer steuert", l)
	}
}
