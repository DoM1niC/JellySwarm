package naming

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// VideoFile ist eine Videodatei (oder ein Ordner, der ein Video ist) samt dem, was der Name verrät.
type VideoFile struct {
	Path        string
	Name        string
	Container   string // Endung ohne Punkt
	Year        *int
	Extra       *ExtraRule // nil = kein Extra
	Format3D    string     // z. B. hsbs; leer = nicht 3D
	IsStub      bool       // Platzhalter für eine Disc (.disc)
	StubType    string
	IsDirectory bool
}

func (f *VideoFile) stem() string {
	if f.IsDirectory {
		return Base(f.Path)
	}
	return Stem(f.Path)
}

// Video ist ein Film oder eine Folge aus einer oder mehreren Dateien, dazu gleichwertige andere Fassungen.
type Video struct {
	Name      string
	Year      *int
	Files     []*VideoFile
	Alternate []*Video
	ExtraType dto.ExtraType
}

// ResolveVideo liest den Namen einer Videodatei; nil, wenn die Endung keine ist. libraryRoot nimmt den Ordner der
// Bibliothek selbst von den Regeln für Extras aus (eine Bibliothek darf „trailers“ heißen).
func (o *Options) ResolveVideo(path string, isDir, parseName bool, libraryRoot string) *VideoFile {
	if path == "" {
		return nil
	}
	f := &VideoFile{Path: path, IsDirectory: isDir, Name: Stem(path)}
	if !isDir {
		if !o.IsVideoFile(path) {
			if !o.IsStubFile(path) {
				return nil
			}
			f.IsStub, f.StubType = true, o.StubType(path)
		}
		f.Container = container(path)
	}
	f.Format3D = o.Format3D(path)
	f.Extra = o.Extra(path, libraryRoot)
	if parseName {
		f.Name, f.Year = o.CleanDateTime(f.Name)
		if name, ok := o.CleanString(f.Name); ok {
			f.Name = name
		}
	}
	return f
}

// CleanDateTime trennt das Jahr vom Titel.
func (o *Options) CleanDateTime(name string) (string, *int) {
	if name == "" {
		return name, nil
	}
	for _, re := range o.cleanDates {
		m, ok := re.match(name)
		if !ok {
			continue
		}
		if y := parseInt(m.value(2)); y != nil {
			return strings.TrimRightFunc(m.value(1), unicode.IsSpace), y
		}
	}
	return name, nil
}

// CleanString entfernt Angaben wie „1080p“ oder „x264“; false, wenn nichts zu entfernen war.
func (o *Options) CleanString(name string) (string, bool) {
	cleaned := false
	for _, re := range o.cleanStrings {
		if m, ok := re.match(name); ok {
			name, cleaned = strings.TrimSpace(m.text("cleaned")), true
		}
	}
	if !cleaned {
		return "", false
	}
	return name, true
}

// StubType liefert, wofür ein Platzhalter steht („Film.dvd.disc“ → dvd).
func (o *Options) StubType(path string) string {
	token := container(Stem(path))
	for _, t := range stubTypes {
		if strings.EqualFold(token, t[0]) {
			return t[1]
		}
	}
	return ""
}

// Format3D liefert die Art des 3D-Bilds aus Angaben wie „3d.hsbs“, sonst leer.
func (o *Options) Format3D(path string) string {
	lower := strings.ToLower(path)
	for _, rule := range format3DRules {
		if !strings.Contains(lower, rule.token) {
			continue
		}
		found := rule.before == ""
		for token := range strings.FieldsFuncSeq(lower, func(r rune) bool { return strings.ContainsRune("()-._[] ", r) }) {
			if !found {
				found = token == rule.before
			} else if token == rule.token {
				return rule.token
			}
		}
	}
	return ""
}

// Extra erkennt Trailer, Szenen, Themenmusik usw. am Datei- oder Ordnernamen, sonst nil.
func (o *Options) Extra(path, libraryRoot string) *ExtraRule {
	isAudio, isVideo := o.IsAudioFile(path), o.IsVideoFile(path)
	if !isAudio && !isVideo {
		return nil
	}
	name := strings.TrimRight(Stem(path), "0123456789") // -trailer2, sample1
	dir := Dir(path)
	folder := Base(dir)
	for i := range o.extras {
		r := &o.extras[i]
		if r.audio && !isAudio || !r.audio && !isVideo {
			continue
		}
		var ok bool
		switch r.Kind {
		case ExtraName:
			ok = strings.EqualFold(name, r.Token)
		case ExtraSuffix:
			ok = hasSuffixFold(name, r.Token)
		case ExtraFolder:
			ok = strings.EqualFold(folder, r.Token) && !strings.EqualFold(dir, libraryRoot)
		}
		if ok {
			return r
		}
	}
	return nil
}

var (
	resolutionRegex   = mustRegex(`[0-9]{2}[0-9]+[ip]`, true)
	multiVersionRegex = mustRegex(`^\[([^]]*)\]`, false)
)

// GroupVideos fasst mehrteilige Videos und – mit multiVersion – verschiedene Fassungen zusammen. collectionType
// „tvshows“ gruppiert nach Staffel und Folge statt nach dem Ordnernamen.
//
// Bei gleichnamigen Dateien (Folge.mkv, Folge.mp4) entscheidet beim Original die Reihenfolge im Verzeichnis. secondary nennt die bisher
// nachrangigen Fassungen, damit die Hauptfassung bleibt, was sie ist; nil = keine bekannt.
func (o *Options) GroupVideos(files []*VideoFile, multiVersion, parseName bool, libraryRoot, collectionType string, secondary func(path string) bool) []*Video {
	var entries []Entry
	for _, f := range files {
		if f.Extra == nil {
			entries = append(entries, Entry{f.Path, f.IsDirectory})
		}
	}
	stacks := o.Stacks(entries)
	stacked := map[Entry]bool{}
	var list []*Video
	for _, s := range stacks {
		v := &Video{Name: s.Name}
		for _, path := range s.Files {
			stacked[Entry{strings.ToLower(path), s.IsDirectory}] = true
			if f := o.ResolveVideo(path, s.IsDirectory, parseName, libraryRoot); f != nil {
				v.Files = append(v.Files, f)
			}
		}
		v.Year = v.Files[0].Year
		list = append(list, v)
	}
	var extras []*Video
	for _, f := range files {
		if len(stacked) > 0 && stacked[Entry{strings.ToLower(f.Path), f.IsDirectory}] {
			continue
		}
		v := &Video{Name: f.Name, Year: f.Year, Files: []*VideoFile{f}}
		if f.Extra == nil {
			list = append(list, v)
			continue
		}
		v.ExtraType = f.Extra.Type
		extras = append(extras, v)
	}
	if multiVersion {
		if secondary != nil {
			slices.SortStableFunc(list, func(a, b *Video) int { return rank(secondary(a.Files[0].Path)) - rank(secondary(b.Files[0].Path)) })
		}
		if collectionType == "tvshows" {
			list = o.groupEpisodes(list)
		} else {
			list = o.groupMovies(list, secondary)
		}
	}
	return append(list, extras...)
}

func rank(later bool) int {
	if later {
		return 1
	}
	return 0
}

// groupMovies fasst zusammen, wenn alle Videos eines Ordners dessen Namen tragen und nur einen Zusatz haben.
func (o *Options) groupMovies(videos []*Video, secondary func(string) bool) []*Video {
	if len(videos) == 0 {
		return videos
	}
	folder := Base(Dir(videos[0].Files[0].Path))
	if utf8.RuneCountInString(folder) <= 1 || !sameYear(videos) {
		return videos
	}
	var primary *Video
	for _, v := range videos {
		stem := v.Files[0].stem()
		if !o.isVersionOf(folder, stem) {
			return videos
		}
		if stem == folder && (primary == nil || secondary == nil || !secondary(v.Files[0].Path)) {
			primary = v
		}
	}
	v := organizeVersions(videos, primary)
	v.Name = folder
	return []*Video{v}
}

func sameYear(videos []*Video) bool {
	year := func(v *Video) int {
		if v.Year == nil {
			return -1
		}
		return *v.Year
	}
	return !slices.ContainsFunc(videos, func(v *Video) bool { return year(v) != year(videos[0]) })
}

func (o *Options) isVersionOf(folder, stem string) bool {
	rest, ok := cutPrefixFold(stem, folder)
	if !ok {
		return false
	}
	rest = strings.TrimSpace(rest)
	if clean, ok := o.CleanString(rest); ok {
		rest = clean
	}
	return rest == "" || strings.IndexByte("-_.", rest[0]) >= 0 || multiVersionRegex.matches(rest)
}

// groupEpisodes fasst Dateien derselben Folge zusammen.
func (o *Options) groupEpisodes(videos []*Video) []*Video {
	if len(videos) < 2 {
		return videos
	}
	var out []*Video
	var keys []string
	groups := map[string][]*Video{}
	for _, v := range videos {
		key := o.episodeKey(v.Files[0].Path)
		if key == "" {
			out = append(out, v)
			continue
		}
		if groups[key] == nil {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], v)
	}
	for _, key := range keys {
		if g := groups[key]; len(g) == 1 {
			out = append(out, g[0])
		} else {
			out = append(out, organizeVersions(g, nil))
		}
	}
	return out
}

// episodeKey nutzt keine geratenen Nummern: Eine zu Unrecht zusammengefasste Datei wäre keine eigene Folge mehr.
func (o *Options) episodeKey(path string) string {
	no := false
	e := o.ParseEpisode(path, false, EpisodeFilter{Optimistic: &no, Quick: true})
	switch {
	case !e.Success:
	case e.IsByDate:
		if e.Year != nil && e.Month != nil && e.Day != nil {
			return fmt.Sprintf("D%d%02d%02d", *e.Year, *e.Month, *e.Day)
		}
	case e.Season != nil && e.Episode != nil:
		return fmt.Sprintf("S%dE%d", *e.Season, *e.Episode)
	}
	return ""
}

// organizeVersions macht aus mehreren Fassungen eine Hauptfassung mit Alternativen: zuerst nach Auflösung
// absteigend, dann der Rest nach Namen. Ein mehrteiliges Video wird bevorzugt.
func organizeVersions(videos []*Video, primary *Video) *Video {
	var with, without []*Video
	var names, otherNames, resolutions []string
	for _, v := range videos {
		name := v.Files[0].stem()
		if m, ok := resolutionRegex.match(name); ok {
			with, names, resolutions = append(with, v), append(names, name), append(resolutions, m.value(0))
		} else {
			without, otherNames = append(without, v), append(otherNames, name)
		}
	}
	sortWith(with, sortKeys(names, true), sortKeys(resolutions, true))
	sortWith(without, sortKeys(otherNames, true), nil)
	videos = append(with, without...)
	if primary == nil {
		primary = videos[0]
		if i := slices.IndexFunc(videos, func(v *Video) bool { return len(v.Files) > 1 }); i >= 0 {
			primary = videos[i]
		}
	}
	primary.Alternate = slices.DeleteFunc(videos, func(v *Video) bool { return v == primary })
	return primary
}

// Entry ist eine Datei oder ein Ordner in einem Verzeichnis.
type Entry struct {
	Path  string
	IsDir bool
}

// Stack ist ein mehrteiliges Video („Film cd1“, „Film cd2“).
type Stack struct {
	Name        string
	IsDirectory bool
	Files       []string
}

// Stacks sucht mehrteilige Videos unter Dateien und Ordnern.
func (o *Options) Stacks(entries []Entry) []Stack {
	type stack struct {
		Stack
		numeric  bool
		partType string
		parts    map[string]bool
	}
	type candidate struct {
		Entry
		matches []stackMatch
	}
	// Sortiert wird erst, was überhaupt nach einem Teil aussieht: Die meisten Namen passen auf keine Regel.
	var candidates []candidate
	for _, e := range entries {
		if !e.IsDir && !o.IsVideoFile(e.Path) && !o.IsStubFile(e.Path) {
			continue
		}
		if ms := o.matchStack(Base(e.Path)); len(ms) > 0 {
			candidates = append(candidates, candidate{e, ms})
		}
	}
	SortBy(candidates, false, func(c candidate) string { return c.Path })
	var order []*stack
	byName := map[string]*stack{}
	for _, c := range candidates {
		for _, m := range c.matches {
			s := byName[m.name]
			if s == nil {
				s = &stack{Stack{m.name, c.IsDir, nil}, m.numeric, m.partType, map[string]bool{}}
				byName[m.name] = s
				order = append(order, s)
			}
			part := strings.ToLower(m.part)
			if len(s.parts) > 0 {
				if s.IsDirectory != c.IsDir || !strings.EqualFold(s.partType, m.partType) || s.parts[part] {
					continue
				}
				if s.numeric != m.numeric {
					break
				}
			}
			s.parts[part] = true
			s.Files = append(s.Files, c.Path)
			break
		}
	}
	var out []Stack
	for _, s := range order {
		if len(s.Files) > 1 {
			out = append(out, s.Stack)
		}
	}
	return out
}

type stackMatch struct {
	name, partType, part string
	numeric              bool
}

func (o *Options) matchStack(name string) (out []stackMatch) {
	for _, r := range o.stacks {
		if m, ok := r.re.match(name); ok {
			out = append(out, stackMatch{m.text("filename"), m.text("parttype"), m.text("number"), r.numeric})
		}
	}
	return out
}
