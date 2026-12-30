package resolve

import (
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/naming"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// enrich ergänzt, was das Original erst vor dem Abruf der Metadaten aus Pfad und Eltern liest (BeforeMetadataRefresh).
func (r *run) enrich(it *store.Item, parent *folder) {
	switch it.Kind {
	case dto.BaseItemKindMovie, dto.BaseItemKindMusicVideo, dto.BaseItemKindTrailer, dto.BaseItemKindSeries:
		if it.ProductionYear == nil {
			_, it.ProductionYear = r.names.CleanDateTime(it.Name)
		}
		if it.ProductionYear == nil && !it.IsInMixedFolder && it.Kind != dto.BaseItemKindSeries {
			_, it.ProductionYear = r.names.CleanDateTime(naming.Base(containing(it)))
		}
	case dto.BaseItemKindSeason, dto.BaseItemKindEpisode:
		series, season := parent.find(dto.BaseItemKindSeries), parent.find(dto.BaseItemKindSeason)
		if series != nil {
			it.SeriesID, it.SeriesName = series.ID, series.Name
		}
		if it.Kind == dto.BaseItemKindSeason {
			break
		}
		if season != nil {
			it.SeasonID, it.SeasonName = season.ID, season.Name
		}
		var folder *store.Item
		if parent != nil {
			folder = parent.item
		}
		FillEpisodeNumbers(it, folder, season, series, false)
	}
	switch {
	case it.IsVideo():
		it.Data.SubtitleFiles = r.sidecars(it, naming.ExternalSubtitle)
		it.Data.AudioFiles = r.sidecars(it, naming.ExternalAudio)
	case it.IsAudio():
		it.Data.LyricFiles = r.sidecars(it, naming.ExternalLyric)
	}
}

// ---- Fassungen und Teile ----

// versions löst die anderen Fassungen eines Videos auf; sie haben dessen Art (LibraryManager.ResolveAlternateVersion).
func (r *run) versions(it *store.Item, parent *folder) (out []*Node) {
	for _, path := range it.Data.LocalAlternateVersions {
		e, ok := r.entry(path)
		if !ok {
			continue
		}
		v := r.resolve(args{Entry: e, parent: parent, ctype: r.ctype})
		if v == nil || !v.IsVideo() {
			continue
		}
		v.Kind, v.ID = it.Kind, r.newID(path, it.Kind)
		v.OwnerID, v.PrimaryVersionID = it.ID, it.ID
		v.IsInMixedFolder = it.IsInMixedFolder
		r.stackParts(v)
		r.enrich(v, parent)
		out = append(out, &Node{Item: v, Parts: r.parts(v)})
	}
	return out
}

// stackParts sucht die übrigen Teile, wenn die Fassung selbst mehrteilig ist.
func (r *run) stackParts(v *store.Item) {
	var files []naming.Entry
	for _, e := range r.read(naming.Dir(v.Path)).entries {
		if !e.IsDir {
			files = append(files, naming.Entry{Path: e.Path})
		}
	}
	for _, s := range r.names.Stacks(files) {
		if strings.EqualFold(s.Files[0], v.Path) {
			v.Data.AdditionalParts = s.Files[1:]
			return
		}
	}
}

func (r *run) parts(it *store.Item) (out []*Node) {
	for _, path := range it.Data.AdditionalParts {
		if e, ok := r.entry(path); ok {
			if p := r.resolve(args{Entry: e}); p != nil && p.IsVideo() {
				p.OwnerID = it.ID
				r.enrich(p, nil)
				out = append(out, &Node{Item: p})
			}
		}
	}
	return out
}

// ---- Extras ----

type extra struct {
	item *store.Item
	rule *naming.ExtraRule
}

// searchesExtras: Nur wer seinen Ordner für sich hat, bekommt die Extras darin.
func searchesExtras(it *store.Item, parent *folder) bool {
	switch {
	case parent == nil || it.IsInMixedFolder || it.Kind == dto.BaseItemKindFolder || it.IsAudio():
		return false
	case it.Kind == dto.BaseItemKindEpisode:
		return len(it.Data.AdditionalParts) > 0 || len(it.Data.LocalAlternateVersions) > 0
	}
	return true
}

// addExtras sucht Trailer, Szenen, Themenmusik usw. (LibraryManager.FindExtras).
func (r *run) addExtras(n *Node, parent *folder) {
	it, dir := n.Item, containing(n.Item)
	if !searchesExtras(it, parent) || strings.EqualFold(parent.item.Path, dir) && searchesExtras(parent.item, parent.parent) {
		return
	}
	owner := r.names.ResolveVideo(it.Path, it.IsFolder || it.IsVideo() && isDisc(it), true, dir)
	if owner == nil {
		return
	}
	var found []extra
	add := func(e Entry, mixed bool) {
		rule := r.extraOf(e.Path, dir, owner)
		if rule == nil {
			return
		}
		x := r.resolve(args{Entry: e, extra: rule.Type})
		if x == nil || !x.IsVideo() && !x.IsAudio() {
			return
		}
		x.ExtraType, x.IsInMixedFolder = dto.P(rule.Type), mixed
		found = append(found, extra{x, rule})
	}
	for _, e := range r.read(dir).entries {
		if r.dotIgnored(e) {
			continue
		}
		if !e.IsDir {
			add(e, false)
			continue
		}
		if _, ok := r.names.ExtraFolderType(e.Name); !ok {
			continue
		}
		files := slices.DeleteFunc(slices.Clone(r.read(e.Path).entries), func(f Entry) bool { return f.IsDir })
		for _, f := range files {
			add(f, len(files) > 1)
		}
	}
	slices.SortFunc(found, func(a, b extra) int { return strings.Compare(a.item.Path, b.item.Path) })
	seen := map[dto.ExtraType]int{}
	for _, x := range found {
		fromFile := x.item.Name
		if x.rule.Kind == naming.ExtraName || x.rule.Kind == naming.ExtraSuffix && strings.EqualFold(x.item.Name, owner.Name) {
			x.item.Name = r.ExtraName(x.rule.Type, seen[x.rule.Type])
			seen[x.rule.Type]++
		}
		r.enrich(x.item, nil)
		to := n.versionOf(x.item.Path)
		x.item.OwnerID = to.Item.ID
		to.Extras = append(to.Extras, &Node{Item: x.item, FileName: fromFile, Touched: r.touched(containing(x.item))})
	}
}

// ExtraName ist der Name, den ein nach seinem Besitzer benanntes Extra bekommt: „Trailer“, „Trailer 2“ … index zählt
// ab 0. Nur solche Namen darf ein neuer Scan ändern, alle anderen stammen vom Benutzer.
func (r *Resolver) ExtraName(t dto.ExtraType, index int) string {
	name := r.text("NameExtra" + string(t))
	if index == 0 {
		return name
	}
	return format(r.text("NameExtraNumbered"), name, strconv.Itoa(index+1))
}

const nameDelimiters = "()-._[]"

func trimName(s string) string {
	return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), nameDelimiters))
}

// extraOf prüft, ob die Datei ein Extra des Besitzers ist: Sie heißt wie er oder liegt in seinem Ordner. Anders als im
// Original macht dessen eigener Name sie nicht dazu, sonst wären alle Folgen der Serie „Extras“ zugleich Extras.
func (r *run) extraOf(path, dir string, owner *naming.VideoFile) *naming.ExtraRule {
	rule := r.names.Extra(path, dir)
	if rule == nil {
		return nil
	}
	name, year := r.names.CleanDateTime(naming.Stem(path))
	name = trimName(name)
	home, stem := naming.Dir(owner.Path), naming.Stem(owner.Path)
	if owner.IsDirectory {
		home, stem = owner.Path, naming.Base(owner.Path)
	}
	startsWith := func(base string) bool {
		base = trimName(base)
		return base != "" && hasPrefixFold(name, base)
	}
	if startsWith(stem) || startsWith(owner.Name) && dto.V(year) == dto.V(owner.Year) {
		return rule
	}
	in := naming.Dir(path)
	if rule.Kind == naming.ExtraFolder {
		in = naming.Dir(in)
	}
	if in == "" || home == "" || !strings.EqualFold(in, home) {
		return nil
	}
	return rule
}

// versionOf liefert die Fassung, nach der ein Extra benannt ist; im Zweifel die Hauptfassung.
func (n *Node) versionOf(extra string) *Node {
	if !n.Item.IsVideo() {
		return n
	}
	best, length := n, matchedLength(n.Item.Path, extra)
	for _, v := range n.Versions {
		if l := matchedLength(v.Item.Path, extra); l > length {
			best, length = v, l
		}
	}
	return best
}

func matchedLength(version, extra string) int {
	stem, name := naming.Stem(version), naming.Stem(extra)
	if stem == "" || !strings.EqualFold(naming.Dir(version), naming.Dir(extra)) || !hasPrefixFold(name, stem) ||
		len(name) == len(stem) || strings.IndexByte(" -_.", name[len(stem)]) < 0 {
		return 0
	}
	return len(stem)
}

// ---- Untertitel, Tonspuren und Liedtexte neben dem Medium ----

type sidecars [naming.ExternalLyric + 1]map[string][]string // Art → Name des Mediums, klein → Dateien

// newSidecars ordnet die Dateien eines Ordners jedem Namen zu, dem noch ein Punkt oder nichts folgt. So kostet das
// Nachsehen je Medium nichts, auch wenn Tausende in einem Ordner liegen.
func (r *run) newSidecars(l *listing) *sidecars {
	s := &sidecars{}
	var files []string
	vobSub := map[string]int{} // .idx nennt die Sprachen, .sub enthält die Bilder: brauchbar nur zusammen
	for _, e := range l.entries {
		if e.IsDir {
			continue
		}
		files = append(files, e.Path)
		switch ext := naming.Ext(e.Path); strings.ToLower(ext) {
		case ".idx":
			vobSub[strings.TrimSuffix(e.Path, ext)] |= 1
		case ".sub":
			vobSub[strings.TrimSuffix(e.Path, ext)] |= 2
		}
	}
	naming.SortBy(files, false, func(f string) string { return f })
	for _, f := range files {
		ext := naming.Ext(f)
		idx, paired := strings.EqualFold(ext, ".idx"), vobSub[strings.TrimSuffix(f, ext)] == 3
		if idx && paired || !strings.EqualFold(ext, ".sub") && r.names.IsSubtitleFile(f) || strings.EqualFold(ext, ".sub") && !paired {
			s.add(naming.ExternalSubtitle, f)
		}
		if r.names.IsAudioFile(f) {
			s.add(naming.ExternalAudio, f)
		}
		if r.names.IsLyricFile(f) {
			s.add(naming.ExternalLyric, f)
		}
	}
	return s
}

func (s *sidecars) add(kind naming.ExternalKind, file string) {
	if s[kind] == nil {
		s[kind] = map[string][]string{}
	}
	stem := strings.ToLower(naming.Stem(file))
	for i := range len(stem) + 1 {
		if i == len(stem) || stem[i] == '.' {
			s[kind][stem[:i]] = append(s[kind][stem[:i]], file)
		}
	}
}

func (r *run) sidecars(it *store.Item, kind naming.ExternalKind) []string {
	l := r.read(containing(it))
	if l.err != nil {
		return []string{}
	}
	name := naming.Stem(it.Path)
	if it.IsVideo() && isDisc(it) {
		name = naming.Base(it.Path)
	}
	files := slices.Clone(l.sidecars()[kind][strings.ToLower(name)])
	files = slices.DeleteFunc(files, func(f string) bool { return f == it.Path })
	if files == nil {
		files = []string{}
	}
	return files
}
