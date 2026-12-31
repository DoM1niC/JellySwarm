package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"git.3dns.eu/3DNS/instant-server/internal/db"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

var (
	imageTypes     = dto.ImageType("").Values()
	metadataFields = dto.MetadataField("").Values()
	upsertItem     = func() string {
		var set []string
		for _, c := range itemColumns[1:] {
			set = append(set, `"`+c+`" = excluded."`+c+`"`)
		}
		return `INSERT INTO "BaseItems" (` + columnList("") + `) VALUES (` + strings.TrimSuffix(strings.Repeat("?, ", len(itemColumns)), ", ") +
			`) ON CONFLICT ("Id") DO UPDATE SET ` + strings.Join(set, ", ")
	}()
)

// noData sind Arten, für die das Original die Spalte Data leer lässt.
var noData = []Kind{dto.BaseItemKindGenre, dto.BaseItemKindAudioBook, dto.BaseItemKindBook, dto.BaseItemKindPerson, dto.BaseItemKindYear,
	dto.BaseItemKindMusicArtist, dto.BaseItemKindPhotoAlbum, dto.BaseItemKindMusicAlbum, dto.BaseItemKindSeason, dto.BaseItemKindStudio,
	dto.BaseItemKindMusicGenre, dto.BaseItemKindLiveTvProgram, dto.BaseItemKindPlaylistsFolder}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "�")
}

func (s *Store) encodeData(i *Item) (any, error) {
	if i.Is(noData...) {
		return nil, nil
	}
	b, err := json.Marshal(i.Data)
	if err != nil {
		return nil, err
	}
	if len(i.Extra) == 0 {
		return string(b), nil
	}
	m := maps.Clone(i.Extra)
	// Diese Werte stehen führend in Spalten; veraltete Kopien würden nur verwirren.
	for _, k := range []string{"Width", "Height", "Size", "DateLastSaved"} {
		delete(m, k)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	b, err = json.Marshal(m)
	return string(b), err
}

func (s *Store) itemValues(i *Item) ([]any, error) {
	data, err := s.encodeData(i)
	if err != nil {
		return nil, err
	}
	var extra any
	if i.ExtraType != nil {
		extra = slices.Index(extraTypes, string(*i.ExtraType))
	}
	media := string(i.MediaType)
	if media == "" {
		media = "Unknown"
	}
	id := func(v dto.ID) any { return dto.NullID(v) }
	list := func(l []string) any { return joinList(l) }
	var artists, albumArtists any // nur bei Musik nicht NULL
	if i.IsAudio() || i.Is(dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicVideo) {
		artists = joinList(i.Artists)
	}
	if i.IsAudio() || i.Is(dto.BaseItemKindMusicAlbum) {
		albumArtists = joinList(i.AlbumArtists)
	}
	return []any{i.ID, TypeName(i.Kind), id(i.ParentID), id(i.TopParentID), id(i.OwnerID), i.ChannelID, id(i.SeriesID), id(i.SeasonID), id(i.PrimaryVersionID),
		nullStr(i.Name), nullStr(i.SortName), nullStr(i.ForcedSortName), nullStr(i.CleanName), nullStr(i.OriginalTitle), nullStr(i.OriginalLanguage), nullStr(s.storedPath(i.Path)), nullStr(i.Overview), nullStr(i.Tagline),
		nullStr(i.OfficialRating), nullStr(i.CustomRating), i.InheritedParentalRating, i.InheritedParentalSubRating, i.CommunityRating, i.CriticRating,
		list(i.Genres), list(i.Studios), list(i.Tags), list(i.ProductionLocations), artists, albumArtists, nullStr(i.Album),
		i.IndexNumber, i.ParentIndexNumber, i.ProductionYear, i.PremiereDate, i.EndDate, i.StartDate, i.DateCreated, i.DateModified,
		i.DateLastRefreshed, i.DateLastSaved, i.DateLastMediaAdded, i.RunTimeTicks, i.Size, i.TotalBitrate, i.Width, i.Height,
		media, extra, i.IsFolder, i.IsInMixedFolder, i.IsLocked, i.IsVirtualItem, i.IsMovie, i.IsSeries, i.IsRepeat,
		nullStr(i.SeriesName), nullStr(i.SeasonName), nullStr(i.PresentationUniqueKey), nullStr(i.SeriesPresentationUniqueKey), nullStr(i.PreferredMetadataLanguage),
		nullStr(i.PreferredMetadataCountryCode), nullStr(i.ExternalID), nullStr(i.ExternalSeriesID), nullStr(i.ExternalServiceID), nullStr(i.EpisodeTitle), nullStr(i.ShowID),
		i.LUFS, i.NormalizationGain, nullStr(i.UnratedType), data}, nil
}

// node ist das Nötigste eines Eintrags, um Vorfahren zu bestimmen.
type node struct {
	id, parent, owner dto.ID
	kind              Kind
	path              string
	locations         []string
	liveTV            bool // die Ansicht „Live-TV“, der oberste Ordner aller Sender und Sendungen
}

// Tree kennt die Elternkette der Einträge und die Bibliotheken.
type Tree struct {
	s         *Store
	q         db.Querier
	nodes     map[dto.ID]*node
	libraries []*node
	loaded    bool
}

// NewTree legt einen Zwischenspeicher für Elternketten an; er gilt nur für kurze Zeit.
func (s *Store) NewTree(q db.Querier) *Tree {
	if q == nil {
		q = s.DB
	}
	return &Tree{s: s, q: q, nodes: map[dto.ID]*node{}}
}

func nodeOf(i *Item) *node {
	return &node{id: i.ID, parent: i.ParentID, owner: i.OwnerID, kind: i.Kind, path: i.Path, locations: i.Data.PhysicalLocationsList,
		liveTV: i.Kind == dto.BaseItemKindUserView && i.Data.ViewType == "livetv"}
}

func (t *Tree) put(i *Item) {
	n := nodeOf(i)
	t.nodes[i.ID] = n
	if i.Kind == dto.BaseItemKindCollectionFolder {
		t.libraries = slices.DeleteFunc(t.libraries, func(x *node) bool { return x.id == n.id })
		t.libraries = append(t.libraries, n)
	}
}

func (t *Tree) load(ctx context.Context, where string, args ...any) ([]*node, error) {
	var l []*node
	err := each(ctx, t.q, `SELECT "Id", "Type", "ParentId", "OwnerId", "Path", CASE WHEN "Type" LIKE '%CollectionFolder' OR "Type" LIKE '%UserView' THEN "Data" END FROM "BaseItems" WHERE `+where, args, func(r *sql.Rows) error {
		n := &node{}
		var typ, data string
		if err := r.Scan(&n.id, &typ, &n.parent, &n.owner, str{&n.path}, str{&data}); err != nil {
			return err
		}
		n.kind, n.path = KindOf(typ), t.s.expandPath(n.path)
		if data != "" {
			var d struct {
				PhysicalLocationsList []string
				ViewType              string
			}
			_ = json.Unmarshal([]byte(data), &d)
			n.locations, n.liveTV = d.PhysicalLocationsList, n.kind == dto.BaseItemKindUserView && d.ViewType == "livetv"
		}
		l = append(l, n)
		return nil
	})
	return l, err
}

func (t *Tree) get(ctx context.Context, id dto.ID) (*node, error) {
	if id.IsEmpty() {
		return nil, nil
	}
	if n, ok := t.nodes[id]; ok {
		return n, nil
	}
	l, err := t.load(ctx, `"Id" = ?`, id)
	if err != nil {
		return nil, err
	}
	var n *node
	if len(l) > 0 {
		n = l[0]
	}
	t.nodes[id] = n
	return n, nil
}

func (t *Tree) loadLibraries(ctx context.Context) error {
	if t.loaded {
		return nil
	}
	l, err := t.load(ctx, `"Type" = ?`, TypeName(dto.BaseItemKindCollectionFolder))
	if err != nil {
		return err
	}
	for _, n := range l {
		if !slices.ContainsFunc(t.libraries, func(x *node) bool { return x.id == n.id }) {
			t.libraries = append(t.libraries, n)
		}
	}
	t.loaded = true
	return nil
}

func (t *Tree) parents(ctx context.Context, n *node) ([]*node, error) {
	var l []*node
	for id, tiefe := n.parent, 0; tiefe < 64; tiefe++ {
		p, err := t.get(ctx, id)
		if err != nil {
			return nil, err
		}
		if p == nil || slices.Contains(l, p) {
			break
		}
		l = append(l, p)
		id = p.parent
	}
	return l, nil
}

// librariesOf ist GetCollectionFolders: hinauf bis zum Ordner unter der Wurzel, dann die Bibliotheken mit diesem Pfad.
func (t *Tree) librariesOf(ctx context.Context, n *node) ([]*node, error) {
	if err := t.loadLibraries(ctx); err != nil {
		return nil, err
	}
	for tiefe := 0; tiefe < 64; tiefe++ {
		p, err := t.get(ctx, n.parent)
		if err != nil {
			return nil, err
		}
		if p != nil && p.kind == dto.BaseItemKindAggregateFolder {
			break
		}
		if p == nil {
			if p, err = t.get(ctx, n.owner); err != nil {
				return nil, err
			}
			if p == nil {
				break
			}
		}
		n = p
	}
	var l []*node
	for _, b := range t.libraries {
		if n.path != "" && (strings.EqualFold(b.path, n.path) || slices.ContainsFunc(b.locations, func(o string) bool { return strings.EqualFold(o, n.path) })) {
			l = append(l, b)
		}
	}
	return l, nil
}

// LibrariesOf liefert die Bibliotheken eines Eintrags.
func (t *Tree) LibrariesOf(ctx context.Context, i *Item) ([]dto.ID, error) {
	l, err := t.librariesOf(ctx, nodeOf(i))
	if err != nil {
		return nil, err
	}
	ids := make([]dto.ID, len(l))
	for x, n := range l {
		ids[x] = n.id
	}
	return ids, nil
}

type context2 struct {
	ancestors []dto.ID
	topParent dto.ID
}

func (t *Tree) describe(ctx context.Context, i *Item) (c context2, err error) {
	n := nodeOf(i)
	eltern, err := t.parents(ctx, n)
	if err != nil {
		return c, err
	}
	kette := append([]*node{n}, eltern...)
	for x, k := range kette {
		top := k.kind == dto.BaseItemKindPlaylistsFolder || k.kind == dto.BaseItemKindBasePluginFolder || k.kind == dto.BaseItemKindChannel || k.liveTV ||
			x+1 < len(kette) && kette[x+1].kind == dto.BaseItemKindAggregateFolder
		if top && c.topParent.IsEmpty() {
			c.topParent = k.id
		}
	}
	add := func(id dto.ID) {
		if !id.IsEmpty() && id != i.ID && !slices.Contains(c.ancestors, id) {
			c.ancestors = append(c.ancestors, id)
		}
	}
	for _, p := range eltern {
		add(p.id)
	}
	bibs, err := t.librariesOf(ctx, n)
	if err != nil {
		return c, err
	}
	for _, b := range bibs {
		if c.topParent != i.ID { // der Medienordner selbst gehört nicht zum Inhalt (wie LinkLibrary)
			add(b.id)
		}
	}
	if i.Kind == dto.BaseItemKindEpisode {
		add(i.SeasonID)
	}
	return c, nil
}

func supportsAncestors(k Kind) bool {
	switch k {
	case dto.BaseItemKindPerson, dto.BaseItemKindGenre, dto.BaseItemKindYear, dto.BaseItemKindStudio, dto.BaseItemKindMusicGenre, dto.BaseItemKindLiveTvProgram:
		return false
	}
	return true
}

// Save legt Einträge an oder überschreibt sie samt Nebentabellen (Anbieter-IDs, Bilder, Schlagworte, Vorfahren, Verknüpfungen).
// SortName, CleanName, PresentationUniqueKey und UnratedType werden ergänzt, wenn sie leer sind.
func (s *Store) Save(ctx context.Context, items ...*Item) error {
	const stapel = 100
	// Bibliotheken zuerst: Die übrigen Einträge tragen sie als Vorfahren.
	oben := func(i *Item) bool {
		return i.Is(dto.BaseItemKindAggregateFolder, dto.BaseItemKindUserRootFolder, dto.BaseItemKindCollectionFolder)
	}
	if len(items) > 1 && slices.ContainsFunc(items, oben) {
		items = slices.Clone(items)
		slices.SortStableFunc(items, func(a, b *Item) int {
			switch x, y := oben(a), oben(b); {
			case x && !y:
				return -1
			case y && !x:
				return 1
			}
			return 0
		})
	}
	items = parentsFirst(items)
	for len(items) > 0 {
		n := min(stapel, len(items))
		if err := s.saveBatch(ctx, items[:n]); err != nil {
			return err
		}
		items = items[n:]
	}
	return nil
}

func parentsFirst(items []*Item) []*Item {
	if len(items) < 2 {
		return items
	}
	m := make(map[dto.ID]*Item, len(items))
	for _, i := range items {
		m[i.ID] = i
	}
	r := make([]*Item, 0, len(m))
	fertig := make(map[dto.ID]bool, len(m))
	var add func(i *Item)
	add = func(i *Item) {
		if i == nil || fertig[i.ID] {
			return
		}
		fertig[i.ID] = true
		add(m[i.ParentID])
		add(m[i.OwnerID])
		r = append(r, m[i.ID])
	}
	for _, i := range items {
		add(i)
	}
	return r
}

func (s *Store) saveBatch(ctx context.Context, items []*Item) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		t := s.NewTree(tx)
		ids := make([]dto.ID, 0, len(items))
		for _, i := range items {
			i.CleanName = CleanValue(i.Name)
			if i.SortName == "" {
				i.SortName = DefaultSortRules.SortNameOf(i)
			}
			if i.PresentationUniqueKey == "" {
				i.PresentationUniqueKey = PresentationKey(i, nil, false, "", nil)
			}
			i.UnratedType = string(UnratedTypeOf(i))
			if i.Kind == dto.BaseItemKindPlaylist && i.Data.PlaylistMediaType != "" {
				i.MediaType = dto.MediaType(i.Data.PlaylistMediaType)
			}
			if i.Kind == dto.BaseItemKindBoxSet && i.Data.DisplayOrder == "" { // Vorgabe des Originals
				i.Data.DisplayOrder = "PremiereDate"
			}
			t.put(i)
			ids = append(ids, i.ID)
		}
		beschr := make([]context2, len(items))
		for x, i := range items {
			var err error
			if beschr[x], err = t.describe(ctx, i); err != nil {
				return err
			}
			i.TopParentID = beschr[x].topParent
			w, err := s.itemValues(i)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, upsertItem, w...); err != nil {
				return err
			}
		}
		in, arg := db.InIDs(tx.Dialect(), `"ItemId"`, ids)
		for _, tab := range []string{"BaseItemProviders", "BaseItemImageInfos", "BaseItemMetadataFields", "ItemValuesMap", "AncestorIds"} {
			if _, err := tx.Exec(ctx, `DELETE FROM "`+tab+`" WHERE `+in, arg); err != nil {
				return err
			}
		}
		werte := map[itemValue]dto.ID{}
		for x, i := range items {
			for k, v := range i.ProviderIDs {
				if v = strings.TrimSpace(v); v == "" || k == "" {
					continue
				}
				if _, err := tx.Exec(ctx, `INSERT INTO "BaseItemProviders" ("ItemId", "ProviderId", "ProviderValue") VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, i.ID, k, nullStr(v)); err != nil {
					return err
				}
			}
			if err := s.saveImages(ctx, tx, i); err != nil {
				return err
			}
			for _, f := range i.LockedFields {
				if n := slices.Index(metadataFields, string(f)); n >= 0 {
					if _, err := tx.Exec(ctx, `INSERT INTO "BaseItemMetadataFields" ("Id", "ItemId") VALUES (?, ?) ON CONFLICT DO NOTHING`, n, i.ID); err != nil {
						return err
					}
				}
			}
			if err := s.saveValues(ctx, tx, i, werte); err != nil {
				return err
			}
			if supportsAncestors(i.Kind) {
				for _, a := range beschr[x].ancestors {
					if _, err := tx.Exec(ctx, `INSERT INTO "AncestorIds" ("ItemId", "ParentItemId") SELECT ?, "Id" FROM "BaseItems" WHERE "Id" = ? ON CONFLICT DO NOTHING`, i.ID, a); err != nil {
						return err
					}
				}
			}
			if err := saveLinks(ctx, tx, i); err != nil {
				return err
			}
		}
		return nil
	})
}

type itemValue struct {
	typ   int
	value string
}

func (s *Store) saveValues(ctx context.Context, tx *db.Tx, i *Item, bekannt map[itemValue]dto.ID) error {
	gesehen := map[dto.ID]bool{}
	add := func(typ int, l []string) error {
		for _, v := range l {
			if strings.TrimSpace(v) == "" || !utf8.ValidString(v) {
				continue
			}
			k := itemValue{typ, v}
			id, ok := bekannt[k]
			if !ok {
				if _, err := tx.Exec(ctx, `INSERT INTO "ItemValues" ("ItemValueId", "Type", "Value", "CleanValue") VALUES (?, ?, ?, ?) ON CONFLICT ("Type", "Value") DO NOTHING`, dto.NewID(), typ, v, CleanValue(v)); err != nil {
					return err
				}
				if err := tx.QueryRow(ctx, `SELECT "ItemValueId" FROM "ItemValues" WHERE "Type" = ? AND "Value" = ?`, typ, v).Scan(&id); err != nil {
					return err
				}
				bekannt[k] = id
			}
			if gesehen[id] {
				continue
			}
			gesehen[id] = true
			if _, err := tx.Exec(ctx, `INSERT INTO "ItemValuesMap" ("ItemValueId", "ItemId") VALUES (?, ?)`, id, i.ID); err != nil {
				return err
			}
		}
		return nil
	}
	if i.IsAudio() || i.Is(dto.BaseItemKindMusicAlbum, dto.BaseItemKindMusicVideo) {
		if err := add(0, i.Artists); err != nil {
			return err
		}
	}
	if i.IsAudio() || i.Is(dto.BaseItemKindMusicAlbum) {
		if err := add(1, i.AlbumArtists); err != nil {
			return err
		}
	}
	for _, w := range []struct {
		typ int
		l   []string
	}{{2, i.Genres}, {3, i.Studios}, {4, i.Tags}} {
		if err := add(w.typ, w.l); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) saveImages(ctx context.Context, tx db.Querier, i *Item) error {
	for _, b := range i.Images {
		n := slices.Index(imageTypes, string(b.Type))
		if n < 0 || b.Path == "" {
			continue
		}
		var hash any
		if b.BlurHash != "" {
			hash = []byte(b.BlurHash)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO "BaseItemImageInfos" ("Id", "ItemId", "Path", "ImageType", "DateModified", "Width", "Height", "Blurhash") VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			orderedID(), i.ID, nullStr(s.storedPath(b.Path)), n, b.DateModified, b.Width, b.Height, hash); err != nil {
			return err
		}
	}
	return nil
}

// SaveImages schreibt nur die Bilder eines Eintrags.
func (s *Store) SaveImages(ctx context.Context, i *Item) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM "BaseItemImageInfos" WHERE "ItemId" = ?`, i.ID); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM "BaseItems" WHERE "Id" = ?`, i.ID).Scan(&n); err != nil || n == 0 {
			return err
		}
		return s.saveImages(ctx, tx, i)
	})
}

// saveLinks: Ordner besitzen alle ihre Verknüpfungen, Videos nur die zu anderen Versionen. Ziele, die es nicht gibt, entfallen.
func saveLinks(ctx context.Context, tx *db.Tx, i *Item) error {
	switch {
	case i.IsFolder:
		if _, err := tx.Exec(ctx, `DELETE FROM "LinkedChildren" WHERE "ParentId" = ?`, i.ID); err != nil {
			return err
		}
	case i.IsVideo():
		if _, err := tx.Exec(ctx, `DELETE FROM "LinkedChildren" WHERE "ParentId" = ? AND "ChildType" IN (2, 3)`, i.ID); err != nil {
			return err
		}
	default:
		return nil
	}
	gesehen := map[dto.ID]bool{}
	for n, l := range i.Links {
		if l.ItemID.IsEmpty() || i.Kind != dto.BaseItemKindPlaylist && gesehen[l.ItemID] {
			continue
		}
		gesehen[l.ItemID] = true
		if _, err := tx.Exec(ctx, `INSERT INTO "LinkedChildren" ("ParentId", "ChildId", "ChildType", "SortOrder") SELECT ?, "Id", CAST(? AS INTEGER), CAST(? AS INTEGER) FROM "BaseItems" WHERE "Id" = ?`, i.ID, int(l.Type), n, l.ItemID); err != nil {
			return err
		}
	}
	return nil
}

// Delete entfernt Einträge mit allem, was darunter hängt. Wiedergabestände bleiben am Platzhalter erhalten
// und werden mit Reattach wieder zugeordnet, wenn der Titel zurückkehrt. Zurück kommen alle entfernten IDs.
func (s *Store) Delete(ctx context.Context, ids ...dto.ID) ([]dto.ID, error) {
	alle := map[dto.ID]bool{}
	for _, id := range ids {
		if !id.IsEmpty() && id != PlaceholderID {
			alle[id] = true
		}
	}
	if len(alle) == 0 {
		return nil, nil
	}
	var liste []dto.ID
	err := s.DB.Tx(ctx, func(tx *db.Tx) error {
		grenze := slices.Collect(maps.Keys(alle))
		for len(grenze) > 0 {
			in1, a1 := db.InIDs(tx.Dialect(), `"ParentId"`, grenze)
			in2, a2 := db.InIDs(tx.Dialect(), `"OwnerId"`, grenze)
			var neu []dto.ID
			if err := each(ctx, tx, `SELECT "Id" FROM "BaseItems" WHERE `+in1+` UNION SELECT "Id" FROM "BaseItems" WHERE `+in2, []any{a1, a2}, func(r *sql.Rows) error {
				var id dto.ID
				if err := r.Scan(&id); err != nil {
					return err
				}
				if !alle[id] {
					alle[id] = true
					neu = append(neu, id)
				}
				return nil
			}); err != nil {
				return err
			}
			grenze = neu
		}
		liste = slices.Collect(maps.Keys(alle))
		if err := detachUserData(ctx, tx, liste); err != nil {
			return err
		}
		in, arg := db.InIDs(tx.Dialect(), `"ItemId"`, liste)
		var personen []dto.ID
		if err := each(ctx, tx, `SELECT DISTINCT "PeopleId" FROM "PeopleBaseItemMap" WHERE `+in, []any{arg}, func(r *sql.Rows) error {
			var id dto.ID
			err := r.Scan(&id)
			personen = append(personen, id)
			return err
		}); err != nil {
			return err
		}
		for _, tab := range []string{"AncestorIds", "AttachmentStreamInfos", "BaseItemImageInfos", "BaseItemMetadataFields", "BaseItemProviders", "BaseItemTrailerTypes",
			"Chapters", "CustomItemDisplayPreferences", "ItemDisplayPreferences", "ItemValuesMap", "KeyframeData", "MediaSegments", "MediaStreamInfos",
			"PeopleBaseItemMap", "TrickplayInfos", "InstantRemoteItems"} {
			if _, err := tx.Exec(ctx, `DELETE FROM "`+tab+`" WHERE `+in, arg); err != nil {
				return err
			}
		}
		for _, x := range [][2]string{{"AncestorIds", "ParentItemId"}, {"LinkedChildren", "ParentId"}, {"LinkedChildren", "ChildId"}} {
			c, a := db.InIDs(tx.Dialect(), `"`+x[1]+`"`, liste)
			if _, err := tx.Exec(ctx, `DELETE FROM "`+x[0]+`" WHERE `+c, a); err != nil {
				return err
			}
		}
		// OwnerId hat kein ON DELETE; erst lösen, dann löschen.
		c, a := db.InIDs(tx.Dialect(), `"Id"`, liste)
		if _, err := tx.Exec(ctx, `UPDATE "BaseItems" SET "OwnerId" = NULL WHERE `+c+` AND "OwnerId" IS NOT NULL`, a); err != nil {
			return err
		}
		c2, a2 := db.InIDs(tx.Dialect(), `"PrimaryVersionId"`, liste)
		if _, err := tx.Exec(ctx, `UPDATE "BaseItems" SET "PrimaryVersionId" = NULL WHERE "PrimaryVersionId" IS NOT NULL AND `+c2, a2); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM "BaseItems" WHERE `+c, a); err != nil {
			return err
		}
		return deleteUnusedPeople(ctx, tx, personen)
	})
	return liste, err
}

func deleteUnusedPeople(ctx context.Context, tx *db.Tx, ids []dto.ID) error {
	if len(ids) == 0 {
		return nil
	}
	c, a := db.InIDs(tx.Dialect(), `"Id"`, ids)
	_, err := tx.Exec(ctx, `DELETE FROM "Peoples" WHERE `+c+` AND NOT EXISTS (SELECT 1 FROM "PeopleBaseItemMap" m WHERE m."PeopleId" = "Peoples"."Id")`, a)
	return err
}

// CleanUnused entfernt Werte und Personen, die kein Eintrag mehr nennt.
func (s *Store) CleanUnused(ctx context.Context) error {
	return s.DB.Tx(ctx, func(tx *db.Tx) error {
		for _, q := range []string{
			`DELETE FROM "ItemValues" WHERE NOT EXISTS (SELECT 1 FROM "ItemValuesMap" m WHERE m."ItemValueId" = "ItemValues"."ItemValueId")`,
			`DELETE FROM "Peoples" WHERE NOT EXISTS (SELECT 1 FROM "PeopleBaseItemMap" m WHERE m."PeopleId" = "Peoples"."Id")`,
		} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
}
