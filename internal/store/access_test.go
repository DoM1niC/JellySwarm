package store

import (
	"testing"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

func TestSichtbar(t *testing.T) {
	t.Parallel()
	s := referenz(t)
	basis := benutzer(t, s)
	items := alle(t, s)
	such := func(k Kind, name string) *Item {
		for _, i := range items {
			if i.Kind == k && (name == "" || i.Name == name) {
				return i
			}
		}
		t.Fatalf("%s %s fehlt", k, name)
		return nil
	}
	filme, serien := such(dto.BaseItemKindCollectionFolder, "Filme"), such(dto.BaseItemKindCollectionFolder, "Serien")
	film, folge := such(dto.BaseItemKindMovie, ""), such(dto.BaseItemKindEpisode, "")
	prüf := func(name string, aendern func(*dto.UserPolicy), i *Item, want bool) {
		t.Helper()
		u := *basis
		u.Policy.IsAdministrator = false
		aendern(&u.Policy)
		ok, err := s.Visible(t.Context(), &u, i)
		if err != nil || ok != want {
			t.Errorf("%s, %s: %v %v", name, i.Name, ok, err)
		}
	}
	nurFilme := func(p *dto.UserPolicy) { p.EnableAllFolders, p.EnabledFolders = false, []dto.ID{filme.ID} }
	prüf("alles", func(*dto.UserPolicy) {}, folge, true)
	prüf("nur Filme", nurFilme, film, true)
	prüf("nur Filme", nurFilme, filme, true)
	prüf("nur Filme", nurFilme, folge, false)
	prüf("nur Filme", nurFilme, serien, false)
	prüf("Serien gesperrt", func(p *dto.UserPolicy) { p.BlockedMediaFolders = []dto.ID{serien.ID} }, folge, false)
	prüf("Serien gesperrt", func(p *dto.UserPolicy) { p.BlockedMediaFolders = []dto.ID{serien.ID} }, film, true)
	prüf("ohne Einstufung gesperrt", func(p *dto.UserPolicy) { p.BlockUnratedItems = []dto.UnratedItem{dto.UnratedItemMovie} }, film, film.InheritedParentalRating != nil)

	for want, bib := range map[bool]*Item{true: filme, false: serien} { // Ansichten gelten so viel wie ihre Bibliothek
		prüf("Ansicht", nurFilme, &Item{ID: dto.NewID(), Kind: dto.BaseItemKindUserView, Name: bib.Name, Data: ItemData{DisplayParentId: bib.ID}}, want)
	}

	liste := &Item{ID: dto.NewID(), Kind: dto.BaseItemKindPlaylist, Name: "Liste", Data: ItemData{OwnerUserId: dto.NewID()}}
	prüf("fremde Liste", func(*dto.UserPolicy) {}, liste, false)
	liste.Data.Shares = []PlaylistShare{{UserId: basis.ID}}
	prüf("geteilte Liste", func(*dto.UserPolicy) {}, liste, true)
	if sehen, aendern := liste.PlaylistAccess(basis.ID); !sehen || aendern {
		t.Error("Freigabe ohne Schreibrecht falsch ausgewertet")
	}
}
