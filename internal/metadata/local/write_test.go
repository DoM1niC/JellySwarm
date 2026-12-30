package local

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

const oldMovie = `<?xml version="1.0" encoding="UTF-8"?>
<movie>
  <title>Alt</title>
  <plot>Alt</plot>
  <TVCOMID>1</TVCOMID>
  <top250>12</top250>
  <epbookmark a="&quot;x&quot;">0.5</epbookmark>
  <hdr><kind>dv</kind><empty/></hdr>
  <notes><![CDATA[a < b]]></notes>
  <traktid>5</traktid>
</movie>
`

const newMovie = "\uFEFF" + `<?xml version="1.0" encoding="utf-8" standalone="yes"?>
<movie>
  <plot>Ein 'Schiff' &amp; ein Tier</plot>
  <lockdata>true</lockdata>
  <lockedfields>Name|Genres</lockedfields>
  <dateadded>2024-02-03 04:05:06</dateadded>
  <title>Alien</title>
  <originaltitle>Alien (1979)</originaltitle>
  <director>Ridley Scott</director>
  <writer>Dan O'Bannon</writer>
  <writer>Ronald Shusett</writer>
  <credits>Dan O'Bannon</credits>
  <credits>Ronald Shusett</credits>
  <trailer>plugin://plugin.video.youtube/play/?video_id=abc</trailer>
  <rating>8.147</rating>
  <year>1979</year>
  <mpaa>FSK-16</mpaa>
  <aspectratio>2.35:1</aspectratio>
  <collectionnumber>8091</collectionnumber>
  <imdbid>tt0078748</imdbid>
  <tmdbid>348</tmdbid>
  <premiered>1979-05-25</premiered>
  <releasedate>1979-05-25</releasedate>
  <criticrating>93</criticrating>
  <runtime>117</runtime>
  <tagline>Im Weltraum hört dich niemand schreien.</tagline>
  <country>UK</country>
  <country>USA</country>
  <genre>Horror</genre>
  <genre>Science Fiction</genre>
  <studio>Brandywine</studio>
  <tag>Raumschiff</tag>
  <traktid>77</traktid>
  <art>
    <poster>/nas/Alien/poster.jpg</poster>
    <fanart>/nas/Alien/fanart.jpg</fanart>
    <fanart>/nas/Alien/fanart2.jpg</fanart>
  </art>
  <isuserfavorite>true</isuserfavorite>
  <userrating>9.5</userrating>
  <playcount>3</playcount>
  <watched>true</watched>
  <lastplayed>2024-03-01 20:15:00</lastplayed>
  <resume>
    <position>90.5</position>
    <total>7020</total>
  </resume>
  <actor>
    <name>Sigourney Weaver</name>
    <role>Ripley</role>
    <type>Actor</type>
    <thumb>/people/Sigourney Weaver.jpg</thumb>
  </actor>
  <actor>
    <name>Bolaji Badejo</name>
    <role>Alien</role>
    <type>Actor</type>
    <sortorder>1</sortorder>
    <thumb>/people/Bolaji Badejo.jpg</thumb>
  </actor>
  <id>tt0078748</id>
  <set>
    <name>Alien Filmreihe</name>
  </set>
  <fileinfo>
    <streamdetails>
      <video>
        <codec>xvid</codec>
        <micodec>xvid</micodec>
        <bitrate>4000000</bitrate>
        <width>1920</width>
        <height>816</height>
        <aspect>2.35:1</aspect>
        <aspectratio>2.35:1</aspectratio>
        <framerate>23.976025</framerate>
        <scantype>progressive</scantype>
        <default>True</default>
        <forced>False</forced>
        <duration>117</duration>
        <durationinseconds>7020</durationinseconds>
      </video>
      <audio>
        <codec>aac</codec>
        <micodec>aac</micodec>
        <language>deu</language>
        <scantype>progressive</scantype>
        <channels>6</channels>
        <samplingrate>48000</samplingrate>
        <default>False</default>
        <forced>False</forced>
      </audio>
    </streamdetails>
  </fileinfo>
  <top250>12</top250>
  <epbookmark a="&quot;x&quot;">0.5</epbookmark>
  <hdr>
    <kind>dv</kind>
    <empty />
  </hdr>
  <notes><![CDATA[a < b]]></notes>
</movie>`

func alien(dir string) *SaveData {
	path := func(n string) string { return filepath.Join(dir, n) }
	it := &store.Item{
		Kind: kMovie, Path: path("Alien.mkv"), Name: "Alien", OriginalTitle: "Alien (1979)", Overview: " Ein <b>&quot;Schiff&quot;</b> & ein\x02 Tier ",
		IsLocked: true, LockedFields: []dto.MetadataField{dto.MetadataFieldName, dto.MetadataFieldGenres}, DateCreated: day(2024, 2, 3, 4, 5, 6),
		CommunityRating: dto.P(8.147), CriticRating: dto.P(93.0), ProductionYear: dto.P(1979), OfficialRating: "FSK-16", PremiereDate: day(1979, 5, 25),
		RunTimeTicks: dto.P(int64(7020) * dto.TicksPerSecond), Tagline: "Im Weltraum hört dich niemand schreien.", ProductionLocations: []string{"USA", "UK"},
		Genres: []string{"Science Fiction", "Horror"}, Studios: []string{"Brandywine"}, Tags: []string{"Raumschiff"},
		ProviderIDs: map[string]string{"Tmdb": "348", "Imdb": "tt0078748", "TmdbCollection": "8091", "Trakt": "77", "a b": "x"},
		Images: []store.Image{
			{Type: dto.ImageTypeBackdrop, Path: path("fanart2.jpg")}, {Type: dto.ImageTypePrimary, Path: path("poster.jpg")}, {Type: dto.ImageTypeBackdrop, Path: path("fanart.jpg")},
		},
	}
	it.Data.AspectRatio = "2.35:1"
	it.Data.TmdbCollectionName = "Alien Filmreihe"
	it.Data.RemoteTrailers = []store.Trailer{{Url: "https://www.youtube.com/watch?v=abc"}}
	return &SaveData{
		Item: it,
		People: []store.Person{
			{Name: "Bolaji Badejo", Role: "Alien", Type: dto.PersonKindActor, SortOrder: dto.P(1)}, {Name: "Sigourney Weaver", Role: "Ripley", Type: dto.PersonKindActor},
			{Name: "Ronald Shusett", Type: dto.PersonKindWriter}, {Name: "Dan O'Bannon", Type: dto.PersonKindWriter}, {Name: "Ridley Scott", Type: dto.PersonKindDirector},
		},
		PersonImage: func(n string) string { return "/people/" + n + ".jpg" },
		MapPath:     func(p string) string { return strings.Replace(p, dir, "/nas/Alien", 1) },
		Streams: []dto.MediaStream{
			{Type: dto.MediaStreamTypeVideo, Codec: "mpeg4", CodecTag: "XVID", BitRate: dto.P(4000000), Width: dto.P(1920), Height: dto.P(816), AspectRatio: "2.35:1", AverageFrameRate: dto.P(23.976025), IsDefault: true},
			{Type: dto.MediaStreamTypeAudio, Codec: "aac", Language: "ger", Channels: dto.P(6), SampleRate: dto.P(48000)},
		},
		UserData: &dto.UserItemDataDto{IsFavorite: true, Rating: dto.P(9.5), PlayCount: 3, Played: true, LastPlayedDate: dto.P(day(2024, 3, 1, 20, 15)), PlaybackPositionTicks: 905_000_000},
	}
}

func TestSaveMovie(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "movie.nfo")
	if err := os.WriteFile(path, []byte(oldMovie), 0o640); err != nil {
		t.Fatal(err)
	}
	o := DefaultNfoOptions()
	o.UserID = dto.MustID("F38E6443-090B-4F7A-BD12-9CFF5020F7BC")
	d := alien(dir)
	if err := SaveNfo(d, o); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != newMovie {
		t.Fatalf("anderer Inhalt:\n%s", firstDiff(string(b), newMovie))
	}
	st, _ := os.Stat(path)
	eq(t, "Rechte", st.Mode().Perm(), 0o640)

	// Unverändert bleibt die Datei liegen
	past := time.Now().Add(-time.Hour)
	_ = os.Chtimes(path, past, past)
	if err := SaveNfo(d, o); err != nil {
		t.Fatal(err)
	}
	st, _ = os.Stat(path)
	eq(t, "unverändert", st.ModTime().Equal(past.Truncate(time.Nanosecond)), true)

	// Was geschrieben wurde, kommt beim Lesen wieder heraus
	d.Item.DateLastSaved = dto.At(past)
	eq(t, "geändert", NfoChanged(d.Item), false)
	r, err := ReadNfo(context.Background(), d.Item, "", o)
	if err != nil {
		t.Fatal(err)
	}
	it := r.Item
	eq(t, "Name", it.Name, "Alien")
	eq(t, "Genres", it.Genres, []string{"Horror", "Science Fiction"})
	eq(t, "IDs", it.ProviderIDs, map[string]string{"Tmdb": "348", "Imdb": "tt0078748", "TmdbCollection": "8091"})
	eq(t, "Wertung", it.CommunityRating, dto.P(8.147))
	eq(t, "Sperren", it.LockedFields, d.Item.LockedFields)
	eq(t, "Trailer", it.Data.RemoteTrailers, d.Item.Data.RemoteTrailers)
	eq(t, "Personen", len(r.People), 5)
	eq(t, "Filmreihe", it.Data.TmdbCollectionName, "Alien Filmreihe")
	eq(t, "Zugefügt", it.DateCreated, d.Item.DateCreated)
	eq(t, "Benutzer", *r.UserData.PlayCount, 3)
	if l, _ := filepath.Glob(filepath.Join(dir, ".instant-*")); len(l) != 0 {
		t.Errorf("Hilfsdateien: %v", l)
	}
}

func firstDiff(a, b string) string {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := range x {
		if i >= len(y) || x[i] != y[i] {
			want := "(Ende)"
			if i < len(y) {
				want = y[i]
			}
			return "Zeile " + strings.Join(x[max(0, i-2):i+1], "\n") + "\nstatt " + want
		}
	}
	return "zu kurz, es fehlt: " + y[len(x)]
}

func TestSaveOthers(t *testing.T) {
	t.Parallel()
	o := NfoOptions{ReleaseDateFormat: "yyyy-MM-dd"}
	render := func(it *store.Item, d SaveData) string {
		d.Item = it
		s := string(RenderNfo(&d, nil, o))
		_, s, _ = strings.Cut(s, "</title>\n")
		return strings.TrimSpace(s)
	}
	ep := &store.Item{Kind: kEpisode, Path: "/tv/x/s0e1.mkv", Name: "Extra", SeriesName: "X", IndexNumber: dto.P(1), ParentIndexNumber: dto.P(0), PremiereDate: day(2020, 1, 2)}
	ep.Data.AirsBeforeSeasonNumber, ep.Data.AirsBeforeEpisodeNumber = dto.P(2), dto.P(5)
	eq(t, "Folge", render(ep, SaveData{}), `<showtitle>X</showtitle>
  <episode>1</episode>
  <season>0</season>
  <aired>2020-01-02</aired>
  <airsbefore_episode>5</airsbefore_episode>
  <airsbefore_season>2</airsbefore_season>
  <displayepisode>5</displayepisode>
  <displayseason>2</displayseason>
  <fileinfo>
    <streamdetails />
  </fileinfo>
</episodedetails>`)
	eq(t, "Serie", render(&store.Item{Kind: kSeries, IsFolder: true, Path: "/tv/x", Name: "X", ProviderIDs: map[string]string{"Tvdb": "42", "Imdb": "tt1"},
		Data: store.ItemData{Status: dto.SeriesStatusEnded, DisplayOrder: "dvd"}}, SaveData{Language: "de"}), `<imdb_id>tt1</imdb_id>
  <displayorder>dvd</displayorder>
  <tvdbid>42</tvdbid>
  <id>42</id>
  <episodeguide>
    <url cache="42.xml">http://www.thetvdb.com/api/1D62F2F90030C444/series/42/all/de.zip</url>
  </episodeguide>
  <season>-1</season>
  <episode>-1</episode>
  <status>Ended</status>
</tvshow>`)
	eq(t, "Staffel", render(&store.Item{Kind: kSeason, IsFolder: true, Path: "/tv/x/2", Name: "S", IndexNumber: dto.P(2)}, SaveData{}), "<seasonnumber>2</seasonnumber>\n</season>")
	eq(t, "Album", render(&store.Item{Kind: kMusicAlbum, IsFolder: true, Path: "/m/a", Name: "A", Artists: []string{"Z", "Y"}, AlbumArtists: []string{"Z"}, Tags: []string{"live"}},
		SaveData{Tracks: []*store.Item{
			{Name: "zwei", IndexNumber: dto.P(2), RunTimeTicks: dto.P(int64(125) * dto.TicksPerSecond)}, {Name: "eins", IndexNumber: dto.P(1)},
		}, People: []store.Person{{Name: "nicht hier", Type: dto.PersonKindActor}}}), `<style>live</style>
  <artist>Y</artist>
  <artist>Z</artist>
  <albumartist>Z</albumartist>
  <track>
    <position>1</position>
    <title>eins</title>
  </track>
  <track>
    <position>2</position>
    <title>zwei</title>
    <duration>02:05</duration>
  </track>
</album>`)
	eq(t, "Künstler", render(&store.Item{Kind: kMusicArtist, IsFolder: true, Path: "/m", Name: "Z", PremiereDate: day(1990, 1, 1), EndDate: day(2000, 1, 1)},
		SaveData{Albums: []*store.Item{{Name: "B", ProductionYear: dto.P(1995)}, {Name: "A", ProductionYear: dto.P(1991)}}}), `<formed>1990-01-01</formed>
  <enddate>2000-01-01</enddate>
  <disbanded>2000-01-01</disbanded>
  <album>
    <title>A</title>
    <year>1991</year>
  </album>
  <album>
    <title>B</title>
    <year>1995</year>
  </album>
</artist>`)
}

func TestNfoEnabledFor(t *testing.T) {
	t.Parallel()
	o := DefaultNfoOptions()
	movie := &store.Item{Kind: kMovie, Path: "/m/a.mkv"}
	eq(t, "Bild", NfoEnabledFor(movie, UpdateImage, o), true)
	eq(t, "Import", NfoEnabledFor(movie, UpdateMetadataImport, o), false)
	o.SaveImagePathsInNfo = false
	eq(t, "Bild ohne Pfade", NfoEnabledFor(movie, UpdateImage, o), false)
	eq(t, "Musiktitel", NfoEnabledFor(&store.Item{Kind: dto.BaseItemKindAudio, Path: "/m/a.mp3"}, UpdateMetadataEdit, o), false)
	eq(t, "Extra", NfoEnabledFor(&store.Item{Kind: kVideo, Path: "/m/a.mkv", ExtraType: dto.P(dto.ExtraTypeClip)}, UpdateMetadataEdit, o), false)
	eq(t, "Kanal", NfoEnabledFor(&store.Item{Kind: kMovie, Path: "/m/a.mkv", ChannelID: dto.NewID()}, UpdateMetadataEdit, o), false)
}

func TestLists(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "Alien [boxset]")
	set := &store.Item{Kind: kBoxSet, Path: dir, Name: "Alien", Overview: "a\nb", ProductionYear: dto.P(1979), PremiereDate: day(1979, 5, 25), DateCreated: day(2024, 2, 3, 4, 5, 6),
		Genres: []string{"Horror"}, Studios: []string{"Fox"}, Tags: []string{"x"}, Tagline: "Nie wieder", OfficialRating: "16", ProviderIDs: map[string]string{"Tmdb": "8091"}}
	set.Data.DisplayOrder = "PremiereDate"
	links := []string{"/m/Alien.mkv", "/m/Aliens & Co.mkv"}
	if err := SaveList(&SaveData{Item: set, LinkedPaths: links, People: []store.Person{{Name: "S", Type: dto.PersonKindActor, Role: "R"}}}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "collection.xml"))
	const want = "\uFEFF" + `<?xml version="1.0" encoding="utf-8" standalone="yes"?>
<Item>
  <ContentRating>16</ContentRating>
  <Added>02/03/2024 04:05:06</Added>
  <LockData>false</LockData>
  <Overview>a
b</Overview>
  <LocalTitle>Alien</LocalTitle>
  <PremiereDate>1979-05-25</PremiereDate>
  <DisplayOrder>PremiereDate</DisplayOrder>
  <ProductionYear>1979</ProductionYear>
  <TmdbId>8091</TmdbId>
  <Taglines>
    <Tagline>Nie wieder</Tagline>
  </Taglines>
  <Genres>
    <Genre>Horror</Genre>
  </Genres>
  <Studios>
    <Studio>Fox</Studio>
  </Studios>
  <Tags>
    <Tag>x</Tag>
  </Tags>
  <Persons>
    <Person>
      <Name>S</Name>
      <Type>Actor</Type>
      <Role>R</Role>
    </Person>
  </Persons>
  <CollectionItems>
    <CollectionItem>
      <Path>/m/Alien.mkv</Path>
    </CollectionItem>
    <CollectionItem>
      <Path>/m/Aliens &amp; Co.mkv</Path>
    </CollectionItem>
  </CollectionItems>
</Item>`
	if string(b) != want {
		t.Fatalf("collection.xml:\n%s", firstDiff(string(b), want))
	}
	r, err := ReadList(context.Background(), set)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "Verweise", r.Links, []LinkedChild{{Path: links[0]}, {Path: links[1]}})
	eq(t, "IDs", r.Item.ProviderIDs, set.ProviderIDs)
	eq(t, "Zugefügt", r.Item.DateCreated, set.DateCreated)
	eq(t, "Kopf", [4]string{r.Item.Name, r.Item.Overview, r.Item.Tagline, r.Item.Data.DisplayOrder}, [4]string{"Alien", "a\nb", "Nie wieder", "PremiereDate"})
	eq(t, "Personen", len(r.People), 1)

	// Wiedergabeliste
	pl := &store.Item{Kind: kPlaylist, Path: filepath.Join(filepath.Dir(dir), "Meine Liste"), Name: "Meine Liste"}
	pl.Data.OwnerUserId = dto.MustID("f38e6443090b4f7abd129cff5020f7bc")
	pl.Data.Shares = []store.PlaylistShare{{UserId: dto.MustID("11111111222233334444555555555555"), CanEdit: true}}
	pl.Data.PlaylistMediaType = "Audio"
	if err := SaveList(&SaveData{Item: pl, LinkedPaths: links}); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(pl.Path, "playlist.xml"))
	if s := string(b); !strings.Contains(s, "<OwnerUserId>f38e6443090b4f7abd129cff5020f7bc</OwnerUserId>") || !strings.Contains(s, "<UserId>11111111-2222-3333-4444-555555555555</UserId>") {
		t.Errorf("playlist.xml: %s", s)
	}
	if r, err = ReadList(context.Background(), pl); err != nil {
		t.Fatal(err)
	}
	eq(t, "Einträge", len(r.Links), 2)
	eq(t, "Besitzer", r.Item.Data.OwnerUserId, pl.Data.OwnerUserId)
	eq(t, "Freigaben", r.Item.Data.Shares, pl.Data.Shares)
	eq(t, "Art", r.Item.Data.PlaylistMediaType, "Audio")

	// Halbe Datei: lieber ein Fehler als eine halbe Liste
	if err := os.WriteFile(filepath.Join(pl.Path, "playlist.xml"), b[:len(b)-200], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadList(context.Background(), pl); !errors.Is(err, errXML) {
		t.Errorf("halbe Datei: %v", err)
	}
	pl.Path = "/listen/a.m3u"
	eq(t, "Pfad zu m3u", ListPath(pl), "/listen/a.xml")
}

// Beliebiger Inhalt darf weder abstürzen noch die Datei bei jedem Speichern wachsen lassen.
func FuzzNfo(f *testing.F) {
	f.Add(oldMovie)
	f.Add(newMovie)
	f.Add("<movie><a>x<b/>y</a><c><![CDATA[<]]></c><d x='1' x='&lt;'>\r\n</d></movie>tt1234567")
	f.Add("<episodedetails><episode>2</episode></episodedetails><EPISODEDETAILS><episode>1</episode></EPISODEDETAILS>")
	f.Fuzz(func(t *testing.T, s string) {
		p := nfoParser{o: DefaultNfoOptions(), layout: dateLayout(""), stat: os.Stat}
		for _, k := range []store.Kind{kMovie, kSeries, kSeason, kEpisode, kMusicAlbum, kMusicVideo} {
			p.parse(s, k, nil)
		}
		namedSeason(s, 1)
		d := &SaveData{Item: &store.Item{Kind: kMovie, Path: "/m/a.mkv", Name: "A"}}
		once := RenderNfo(d, []byte(s), p.o)
		if twice := RenderNfo(d, once, p.o); string(once) != string(twice) {
			t.Errorf("zweites Speichern ändert die Datei:\n%s\n---\n%s", once, twice)
		}
	})
}
