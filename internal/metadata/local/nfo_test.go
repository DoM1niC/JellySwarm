package local

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Portiert aus tests/Jellyfin.XbmcMetadata.Tests (v12.4), samt Testdaten.

const fakeImage = "/media/movies/Justice League (2017).jpg"

type fakeInfo struct{ fs.FileInfo }

func (fakeInfo) Mode() fs.FileMode  { return 0o644 }
func (fakeInfo) Size() int64        { return 1 }
func (fakeInfo) ModTime() time.Time { return time.Unix(1, 0) }

func parseFile(t *testing.T, name string, kind store.Kind) *Result {
	t.Helper()
	o := DefaultNfoOptions()
	o.UserID = dto.MustID("F38E6443-090B-4F7A-BD12-9CFF5020F7BC")
	p := nfoParser{o: o, layout: dateLayout(o.ReleaseDateFormat), stat: func(p string) (fs.FileInfo, error) {
		if p == fakeImage {
			return fakeInfo{}, nil
		}
		return nil, fs.ErrNotExist
	}}
	r, err := p.file(context.Background(), filepath.Join("testdata", name), kind, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func eq[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: %#v statt %#v", what, got, want)
	}
}

func day(y int, m time.Month, d int, hms ...int) dto.Time {
	hms = append(hms, 0, 0, 0)
	return dto.At(time.Date(y, m, d, hms[0], hms[1], hms[2], 0, time.UTC))
}

func ofType(r *Result, k dto.PersonKind) (l []store.Person) {
	for _, p := range r.People {
		if p.Type == k {
			l = append(l, p)
		}
	}
	return l
}

func byRole(t *testing.T, r *Result, role string) store.Person {
	t.Helper()
	i := slices.IndexFunc(r.People, func(p store.Person) bool { return p.Role == role })
	if i < 0 {
		t.Fatalf("Rolle %q fehlt", role)
	}
	return r.People[i]
}

func sorted(l []string) []string { return slices.Sorted(slices.Values(l)) }

func TestMovie(t *testing.T) {
	t.Parallel()
	r := parseFile(t, "Justice League.nfo", kMovie)
	it := r.Item
	eq(t, "OriginalTitle", it.OriginalTitle, "Justice League")
	eq(t, "Tagline", it.Tagline, "Justice for all.")
	eq(t, "IDs", it.ProviderIDs, map[string]string{"Imdb": "tt0974015", "Tmdb": "141052", "TmdbCollection": "702342"})
	eq(t, "Genres", sorted(it.Genres), []string{"Action", "Adventure", "Fantasy", "Sci-Fi"})
	eq(t, "PremiereDate", it.PremiereDate, day(2017, 11, 15))
	eq(t, "EndDate", it.EndDate, day(2017, 11, 16))
	eq(t, "Studios", it.Studios, []string{"DC Comics"})
	eq(t, "AspectRatio", it.Data.AspectRatio, "1.777778")
	eq(t, "3D", it.Data.Video3DFormat, dto.Video3DFormatHalfSideBySide)
	eq(t, "Größe", [2]int{it.Width, it.Height}, [2]int{1920, 1080})
	eq(t, "Laufzeit", dto.V(it.RunTimeTicks), 6268*dto.TicksPerSecond)
	eq(t, "HasSubtitles", it.Data.HasSubtitles, true)
	eq(t, "CriticRating", dto.V(it.CriticRating), 7.6)
	eq(t, "CustomRating", it.CustomRating, "8.7")
	eq(t, "Sprache", it.PreferredMetadataLanguage+it.PreferredMetadataCountryCode, "enus")
	eq(t, "Trailer", it.Data.RemoteTrailers, []store.Trailer{{Url: "https://www.youtube.com/watch?v=dQw4w9WgXcQ"}})
	eq(t, "Personen", len(r.People), 20)
	var writers []string
	for _, p := range ofType(r, dto.PersonKindWriter) {
		writers = append(writers, p.Name)
	}
	eq(t, "Autoren", sorted(writers), []string{"Jerry Siegel", "Joe Shuster", "Test"})
	if d := ofType(r, dto.PersonKindDirector); len(d) != 1 || d[0].Name != "Zack Snyder" {
		t.Errorf("Regie: %v", d)
	}
	eq(t, "Schauspieler", len(ofType(r, dto.PersonKindActor)), 15)
	a := byRole(t, r, "Aquaman")
	eq(t, "Aquaman", a.Name, "Jason Momoa")
	eq(t, "Aquaman", dto.V(a.SortOrder), 5)
	eq(t, "Aquaman", a.ImageURL, "https://m.media-amazon.com/images/M/MV5BMTI5MTU5NjM1MV5BMl5BanBnXkFtZTcwODc4MDk0Mw@@._V1_SX1024_SY1024_.jpg")
	if l := ofType(r, dto.PersonKindLyricist); len(l) != 1 || l[0].Name != "Test Lyricist" {
		t.Errorf("Liedtexte: %v", l)
	}
	eq(t, "DateCreated", it.DateCreated, day(2019, 8, 6, 9, 1, 18))
	eq(t, "UserData", r.UserData, &UserData{Played: dto.P(true), PlayCount: dto.P(2), LastPlayed: dto.P(day(2021, 2, 11, 7, 47, 23))})
	eq(t, "Filmreihe", it.Data.TmdbCollectionName, "Justice League Collection")

	want := map[dto.ImageType]string{
		dto.ImageTypePrimary:  "http://image.tmdb.org/t/p/original/9rtrRGeRnL0JKtu9IMBWsmlmmZz.jpg",
		dto.ImageTypeLogo:     "https://assets.fanart.tv/fanart/movies/141052/hdmovielogo/justice-league-5865bf95cbadb.png",
		dto.ImageTypeBanner:   "https://assets.fanart.tv/fanart/movies/141052/moviebanner/justice-league-586017e95adbd.jpg",
		dto.ImageTypeThumb:    "https://assets.fanart.tv/fanart/movies/141052/moviethumb/justice-league-585fb155c3743.jpg",
		dto.ImageTypeArt:      "https://assets.fanart.tv/fanart/movies/141052/hdmovieclearart/justice-league-5865c23193041.png",
		dto.ImageTypeDisc:     "https://assets.fanart.tv/fanart/movies/141052/moviedisc/justice-league-5a3af26360617.png",
		dto.ImageTypeBackdrop: "https://assets.fanart.tv/fanart/movies/141052/moviebackground/justice-league-5793f518c6d6e.jpg",
	}
	got := map[dto.ImageType]string{}
	for _, b := range r.RemoteImages {
		got[b.Type] = b.URL
	}
	eq(t, "Adressen", got, want)
	eq(t, "Anzahl Adressen", len(r.RemoteImages), 7)
	if len(r.Images) != 1 || r.Images[0].Path != fakeImage {
		t.Errorf("Bilddateien: %v", r.Images)
	}
}

func TestURLFiles(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		file, provider, id string
		kind               store.Kind
	}{
		{"Tmdb.nfo", "Tmdb", "30287", kMovie}, {"Imdb.nfo", "Imdb", "tt0944947", kMovie}, {"Tvdb.nfo", "Tvdb", "121361", kSeries},
		{"Radarr.nfo", "Tmdb", "583689", kMovie}, {"Radarr.nfo", "Imdb", "tt4154796", kMovie},
	} {
		eq(t, c.file, parseFile(t, c.file, c.kind).Item.ProviderIDs[c.provider], c.id)
	}
}

func TestFanartTag(t *testing.T) {
	t.Parallel()
	r := parseFile(t, "Fanart.nfo", kMovie)
	var l []string
	for _, b := range r.RemoteImages {
		if b.Type == dto.ImageTypeBackdrop {
			l = append(l, b.URL)
		}
	}
	eq(t, "Hintergrund", l, []string{"https://assets.fanart.tv/fanart/movies/141052/moviebackground/justice-league-5a5332c7b5e77.jpg"})
}

func TestEscapedCharacters(t *testing.T) {
	t.Parallel()
	it := parseFile(t, "Lilo & Stitch.nfo", kMovie).Item
	eq(t, "Name", it.Name, "Lilo & Stitch")
	eq(t, "OriginalTitle", it.OriginalTitle, "Lilo & Stitch")
	eq(t, "Filmreihe", it.Data.TmdbCollectionName, "Lilo & Stitch Collection")
	if !strings.HasPrefix(it.Overview, ">>") || !strings.HasSuffix(it.Overview, "<<") {
		t.Errorf("Overview: %q", it.Overview)
	}
	// <uniqueid type="tmdbcol"> wird zu TmdbCollection
	eq(t, "TmdbCollection", it.ProviderIDs["TmdbCollection"], "97020")
	if _, ok := it.ProviderIDs["tmdbcol"]; ok {
		t.Error("tmdbcol wurde nicht umbenannt")
	}
}

func TestCommunityRating(t *testing.T) {
	t.Parallel()
	eq(t, "gültig", parseFile(t, "CommunityRating.nfo", kMovie).Item.CommunityRating, dto.P(7.5))
	eq(t, "Komma", parseFile(t, "CommunityRating_Comma.nfo", kMovie).Item.CommunityRating, dto.P(7.5))
	eq(t, "außerhalb", parseFile(t, "CommunityRating_OutOfRange.nfo", kMovie).Item.CommunityRating, nil)
	it := parseFile(t, "Ratings_NotFinite.nfo", kMovie).Item
	eq(t, "unendlich", it.CommunityRating, nil)
	eq(t, "unendlich", it.CriticRating, nil)
}

func TestMissingArguments(t *testing.T) {
	t.Parallel()
	for _, k := range []store.Kind{kMovie, kSeries, kSeason, kEpisode, kMusicAlbum, kMusicArtist, kMusicVideo} {
		if _, err := ReadNfoFile(context.Background(), "", k, nil, DefaultNfoOptions()); err == nil {
			t.Errorf("%s: leerer Pfad ohne Fehler", k)
		}
	}
	if _, err := ReadNfoFile(context.Background(), "testdata/U2.nfo", "", nil, DefaultNfoOptions()); err == nil {
		t.Error("fehlende Art ohne Fehler")
	}
	if _, err := ReadNfoFile(context.Background(), "testdata/fehlt.nfo", kMovie, nil, DefaultNfoOptions()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("fehlende Datei: %v", err)
	}
}

func TestEpisode(t *testing.T) {
	t.Parallel()
	r := parseFile(t, "The Bone Orchard.nfo", kEpisode)
	it := r.Item
	eq(t, "Name", it.Name, "The Bone Orchard")
	eq(t, "Serie", it.SeriesName, "American Gods")
	eq(t, "Nummern", [3]int{dto.V(it.ParentIndexNumber), dto.V(it.IndexNumber), dto.V(it.Data.IndexNumberEnd)}, [3]int{1, 1, 1})
	eq(t, "Overview", it.Overview, "When Shadow Moon is released from prison early after the death of his wife, he meets Mr. Wednesday and is recruited as his bodyguard. Shadow discovers that this may be more than he bargained for.")
	eq(t, "Laufzeit", it.RunTimeTicks, dto.P(int64(0)))
	eq(t, "Freigabe", it.OfficialRating, "16")
	eq(t, "Genres", sorted(it.Genres), []string{"Drama", "Mystery", "Sci-Fi & Fantasy"})
	eq(t, "PremiereDate", it.PremiereDate, day(2017, 4, 30))
	eq(t, "Jahr", dto.V(it.ProductionYear), 2017)
	eq(t, "Studios", it.Studios, []string{"Starz"})
	eq(t, "Specials", [3]int{dto.V(it.Data.AirsAfterSeasonNumber), dto.V(it.Data.AirsBeforeSeasonNumber), dto.V(it.Data.AirsBeforeEpisodeNumber)}, [3]int{2, 3, 1})
	eq(t, "Imdb", it.ProviderIDs["Imdb"], "tt5017734")
	eq(t, "Tmdb", it.ProviderIDs["Tmdb"], "1276153")
	if w := ofType(r, dto.PersonKindWriter); len(w) != 2 || w[0].Name != "Bryan Fuller" || w[1].Name != "Michael Green" {
		t.Errorf("Autoren: %v", w)
	}
	eq(t, "Regie", ofType(r, dto.PersonKindDirector)[0].Name, "David Slade")
	eq(t, "Schauspieler", len(ofType(r, dto.PersonKindActor)), 11)
	a := byRole(t, r, "Shadow Moon")
	eq(t, "Shadow", a.Name, "Ricky Whittle")
	eq(t, "Shadow", a.SortOrder, dto.P(0))
	eq(t, "Shadow", a.ImageURL, "http://image.tmdb.org/t/p/original/cjeDbVfBp6Qvb3C74Dfy7BKDTQN.jpg")
	eq(t, "DateCreated", it.DateCreated, day(2017, 10, 7, 14, 25, 47))
}

func TestMultiEpisode(t *testing.T) {
	t.Parallel()
	const first = "A new Stargate team embarks on a dangerous mission to a distant galaxy, where they discover a mythical lost city -- and a deadly new enemy."
	for _, f := range []string{"Rising.nfo", "Rising-Reversed.nfo"} {
		it := parseFile(t, f, kEpisode).Item
		eq(t, f, it.Name, "Rising (1) / Rising (2)")
		eq(t, f, [3]int{dto.V(it.ParentIndexNumber), dto.V(it.IndexNumber), dto.V(it.Data.IndexNumberEnd)}, [3]int{1, 1, 2})
		eq(t, f, it.Overview, first+" / Sheppard tries to convince Weir to mount a rescue mission to free Colonel Sumner, Teyla, and the others captured by the Wraith.")
		eq(t, f, it.PremiereDate, day(2004, 7, 16))
		eq(t, f, dto.V(it.ProductionYear), 2004)
	}
	it := parseFile(t, "Stargate Atlantis S01E01-E04.nfo", kEpisode).Item
	eq(t, "Name", it.Name, "Rising / Hide and Seek / Thirty-Eight Minutes")
	eq(t, "OriginalTitle", it.OriginalTitle, "Rising (1) / Rising (2) / Hide and Seek / Thirty-Eight Minutes")
	eq(t, "Nummern", [3]int{dto.V(it.ParentIndexNumber), dto.V(it.IndexNumber), dto.V(it.Data.IndexNumberEnd)}, [3]int{1, 1, 4})
	eq(t, "Overview", it.Overview, first)
	eq(t, "PremiereDate", it.PremiereDate, day(2004, 7, 16))
	eq(t, "Jahr", dto.V(it.ProductionYear), 2004)
}

func TestThumbWithoutAspect(t *testing.T) {
	t.Parallel()
	r := parseFile(t, "Sonarr-Thumb.nfo", kEpisode)
	if len(r.RemoteImages) != 1 || r.RemoteImages[0].Type != dto.ImageTypePrimary || r.RemoteImages[0].URL != "https://artworks.thetvdb.com/banners/episodes/359095/7081317.jpg" {
		t.Errorf("Bilder: %v", r.RemoteImages)
	}
}

func TestMusic(t *testing.T) {
	t.Parallel()
	it := parseFile(t, "The Best of 1980-1990.nfo", kMusicAlbum).Item
	eq(t, "Name", it.Name, "The Best of 1980-1990")
	eq(t, "Jahr", dto.V(it.ProductionYear), 1989)
	eq(t, "Genres", it.Genres, []string{"Pop"})
	if !slices.Contains(it.Tags, "Rock/Pop") {
		t.Errorf("Tags: %v", it.Tags)
	}
	eq(t, "Overview", it.Overview, "The Best of 1980-1990 is the first greatest hits compilation by Irish rock band U2, released in November 1998. It mostly contains the group's hit singles from the eighties but also mixes in some live staples as well as one new recording, Sweetest Thing. In April 1999, a companion video (featuring music videos and live footage) was released. The album was followed by another compilation, The Best of 1990-2000, in 2002.\nA limited edition version containing a special B-sides disc was released on the same date as the single-disc version. At the time of release, the official word was that the 2-disc album would be available the first week the album went on sale, then pulled from the stores. While this threat never materialized, it did result in the 2-disc version being in very high demand. Both versions charted in the Billboard 200.\nThe boy on the cover is Peter Rowan, brother of Bono's friend Guggi (real name Derek Rowan) of the Virgin Prunes. He also appears on the covers of the early EP Three, two of the band's first three albums (Boy and War), and Early Demos.")

	it = parseFile(t, "U2.nfo", kMusicArtist).Item
	eq(t, "Name", it.Name+it.SortName, "U2U2")
	eq(t, "MusicBrainz", it.ProviderIDs["MusicBrainzArtist"], "a3cb23fc-acd3-4ce0-8f36-1e5aa6a18432")
	eq(t, "Genres", it.Genres, []string{"Rock"})

	it = parseFile(t, "Dancing Queen.nfo", kMusicVideo).Item
	eq(t, "Name", it.Name, "Dancing Queen")
	eq(t, "Künstler", it.Artists, []string{"ABBA"})
	eq(t, "Album", it.Album, "Arrival")
}

func TestSeason(t *testing.T) {
	t.Parallel()
	r := parseFile(t, "Season 01.nfo", kSeason)
	it := r.Item
	eq(t, "Name", it.Name, "Season 1")
	eq(t, "Nummer", dto.V(it.IndexNumber), 1)
	eq(t, "Gesperrt", it.IsLocked, false)
	eq(t, "Jahr", dto.V(it.ProductionYear), 2019)
	eq(t, "PremiereDate", it.PremiereDate, day(2019, 11, 8))
	eq(t, "DateCreated", it.DateCreated, day(2020, 6, 14, 17, 26, 51))
	eq(t, "Personen", [2]int{len(r.People), len(ofType(r, dto.PersonKindActor))}, [2]int{10, 10})
	a := byRole(t, r, "Nini")
	eq(t, "Nini", a.Name, "Olivia Rodrigo")
	eq(t, "Nini", a.SortOrder, dto.P(0))
	eq(t, "Nini", a.ImageURL, "/config/metadata/People/O/Olivia Rodrigo/poster.jpg")
}

func TestSeries(t *testing.T) {
	t.Parallel()
	r := parseFile(t, "American Gods.nfo", kSeries)
	it := r.Item
	eq(t, "OriginalTitle", it.OriginalTitle, "American Gods")
	eq(t, "Tagline", it.Tagline, "")
	eq(t, "Laufzeit", it.RunTimeTicks, dto.P(int64(0)))
	eq(t, "IDs", [3]string{it.ProviderIDs["Tmdb"], it.ProviderIDs["Tvdb"], it.ProviderIDs["Imdb"]}, [3]string{"46639", "253573", "tt11111"})
	eq(t, "Genres", sorted(it.Genres), []string{"Drama", "Mystery", "Sci-Fi & Fantasy"})
	eq(t, "PremiereDate", it.PremiereDate, day(2017, 4, 30))
	eq(t, "Studios", it.Studios, []string{"Starz"})
	eq(t, "Sendezeit", it.Data.AirTime, "9 PM")
	eq(t, "Sendetage", it.Data.AirDays, []string{"Friday"})
	eq(t, "Status", it.Data.Status, dto.SeriesStatusEnded)
	eq(t, "Personen", [2]int{len(r.People), len(ofType(r, dto.PersonKindActor))}, [2]int{6, 6})
	a := byRole(t, r, "Mad Sweeney")
	eq(t, "Sweeney", a.Name, "Pablo Schreiber")
	eq(t, "Sweeney", a.SortOrder, dto.P(3))
	eq(t, "Sweeney", a.ImageURL, "http://image.tmdb.org/t/p/original/uo8YljeePz3pbj7gvWXdB4gOOW4.jpg")
	eq(t, "DateCreated", it.DateCreated, day(2017, 10, 7, 14, 25, 47))
}

func TestSeriesStatus(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]dto.SeriesStatus{
		"Ended": "Ended", "Cancelled": "Ended", "Continuing": "Continuing", "Returning": "Continuing", "Returning Series": "Continuing",
		"Unreleased": "Unreleased", "XXX": "",
	} {
		eq(t, in, seriesStatus(in), want)
	}
}

func TestMoviePaths(t *testing.T) {
	t.Parallel()
	dir := "/media/movies/Avengers Endgame"
	for _, c := range []struct {
		it   store.Item
		want []string
	}{
		{store.Item{Kind: kMovie, Path: "/media/movies/Avengers Endgame.mp4", IsInMixedFolder: true}, []string{"/media/movies/Avengers Endgame.nfo"}},
		{store.Item{Kind: kMovie, Path: dir + "/Avengers Endgame.mp4"}, []string{dir + "/movie.nfo", dir + "/Avengers Endgame.nfo"}},
		{store.Item{Kind: kMovie, Path: dir, Data: store.ItemData{VideoType: dto.VideoTypeDvd}},
			[]string{dir + "/VIDEO_TS/VIDEO_TS.nfo", dir + "/movie.nfo", dir + "/Avengers Endgame.nfo"}},
	} {
		eq(t, c.it.Path, NfoPaths(&c.it), c.want)
	}
}

func TestBrokenFiles(t *testing.T) {
	t.Parallel()
	p := nfoParser{o: DefaultNfoOptions(), layout: dateLayout(""), stat: os.Stat}
	name := func(xml string) string { return p.parse(xml, kMovie, nil).Item.Name }
	eq(t, "nicht maskiert", name("<movie><title>Tom & Jerry &nbsp; &#8211;</title></movie>"), "Tom & Jerry &nbsp; –")
	eq(t, "abgeschnitten", name("<movie><title>Alien</title><plot>Im Weltall"), "Alien")
	eq(t, "falsch geschachtelt", name("<movie><title>Alien</title><set><name>X</set></movie>"), "Alien")
	eq(t, "Steuerzeichen", name("<movie><title>A\x01B</title></movie>"), "A\x01B")
	eq(t, "CDATA und Kommentar", name("<?xml version='1.0'?><!-- x --><movie><!-- <title>nein</title> --><title><![CDATA[A <b> & C]]></title></movie>"), "A <b> & C")
	eq(t, "DTD", name(`<!DOCTYPE movie [<!ENTITY x SYSTEM "file:///etc/passwd">]><movie><title>&x;</title></movie>`), "&x;")
	eq(t, "leer", name(""), "")
	eq(t, "Tiefe", name(strings.Repeat("<a>", 100000)+"</a>"), "")
	if _, err := parseXML("<a>" + strings.Repeat("<b/>", maxXMLNodes+1) + "</a>"); err == nil {
		t.Error("zu viele Elemente werden angenommen")
	}
	eq(t, "Latin-1", decodeText([]byte("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><a>M\xFCller</a>")), "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><a>Müller</a>")
	eq(t, "UTF-16", decodeText([]byte("\xFF\xFEa\x00\xFC\x00")), "aü")
	// Eine NFO-Datei darf keine beliebigen Dateien als Bild unterschieben
	r := p.parse("<movie><thumb>/etc/passwd</thumb><thumb aspect='banner'>file:///etc/passwd</thumb><fanart><thumb>smb://x/y.jpg</thumb></fanart></movie>", kMovie, nil)
	eq(t, "fremde Dateien", len(r.Images)+len(r.RemoteImages), 0)
}

func TestNamedSeason(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	season := filepath.Join(dir, "Season 02")
	if err := os.Mkdir(season, 0o755); err != nil {
		t.Fatal(err)
	}
	nfo := `<tvshow><namedseason number="1">Eins</namedseason><namedseason number="2">Buch Zwei</namedseason></tvshow>` + "\nhttps://www.thetvdb.com/?tab=series&id=1"
	if err := os.WriteFile(filepath.Join(dir, "tvshow.nfo"), []byte(nfo), 0o644); err != nil {
		t.Fatal(err)
	}
	it := &store.Item{Kind: kSeason, Path: season, IndexNumber: dto.P(2)}
	r, err := ReadNfo(context.Background(), it, dir, DefaultNfoOptions())
	if err != nil || r == nil {
		t.Fatal(r, err)
	}
	eq(t, "Name", r.Item.Name, "Buch Zwei")
	it.IndexNumber = dto.P(3)
	if r, err = ReadNfo(context.Background(), it, dir, DefaultNfoOptions()); r != nil || err != nil {
		t.Errorf("unbenannte Staffel: %v, %v", r, err)
	}
}

// Bösartig gebaute Dateien an der Größengrenze dürfen den Server nicht minutenlang beschäftigen.
func TestHostileFiles(t *testing.T) {
	t.Parallel()
	const size = 4 << 20
	many := func(f func(i int) string) string {
		var b strings.Builder
		for i := 0; b.Len() < size; i++ {
			b.WriteString(f(i))
		}
		return b.String()
	}
	same := func(s string) string { return strings.Repeat(s, size/len(s)) }
	num := strconv.Itoa
	for name, s := range map[string]string{
		"Tags":     "<movie>" + many(func(i int) string { return "<tag>" + num(i) + "</tag>" }) + "</movie>",
		"Genres":   "<movie><genre>" + many(func(i int) string { return num(i) + "/" }) + "</genre></movie>",
		"Personen": "<movie>" + many(func(i int) string { return "<actor><name>" + num(i) + "</name></actor>" }) + "</movie>",
		"Autoren":  "<movie><credits>" + many(func(i int) string { return num(i) + "/" }) + "</credits></movie>",
		"Trailer": "<movie>" + many(func(i int) string {
			return "<trailer>plugin://plugin.video.youtube/play/?video_id=" + num(i) + "</trailer>"
		}) + "</movie>",
		"IDs":          "<movie>" + many(func(i int) string { return "<uniqueid type='" + num(i) + "'>1</uniqueid>" }) + "</movie>",
		"offen":        "<movie>" + same("<a>"),
		"Attribute":    "<movie " + many(func(i int) string { return "a" + num(i) + "='1' " }) + "/>",
		"Entitäten":    "<movie><title>" + same("&#x26;&") + "</title></movie>",
		"Kommentare":   "<movie>" + same("<!---->x") + "</movie>",
		"DTD":          same("<!DOCTYPE [") + "</movie>",
		"Folgen":       same("<episodedetails><episode>1</episode></episodedetails>"),
		"Folgenenden":  same("</episodedetails>"),
		"Folge halb":   same("</episodedetail"),
		"Schließtags":  same("</"),
		"Adressen":     same("themoviedb.org/movie/tt"),
		"Zeilen":       "<movie><plot>" + same("\r\n") + "</plot></movie>",
		"Leerraum":     "<movie><title>" + same(" ") + "x</title></movie>",
		"verschachtel": same("<a><b><c>") + same("</c></b></a>"),
	} {
		p := nfoParser{o: DefaultNfoOptions(), layout: dateLayout(""), stat: os.Stat}
		for _, k := range []store.Kind{kMovie, kEpisode} {
			start := time.Now()
			p.parse(s, k, nil)
			parsed := time.Since(start)
			RenderNfo(&SaveData{Item: &store.Item{Kind: k, Path: "/m/a.mkv"}}, []byte(s), p.o)
			if d := time.Since(start); d > 3*time.Second {
				t.Errorf("%s als %s: Lesen %v, Schreiben %v", name, k, parsed, d-parsed)
			}
		}
	}
}
