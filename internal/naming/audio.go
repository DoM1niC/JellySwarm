package naming

import (
	"cmp"
	"slices"
	"strings"
)

var albumClean = mustRegex(`[-\.\(\)\s]+`, false)

// IsMultiPartAlbum erkennt Ordner eines mehrteiligen Albums wie „CD 1“ oder „Disc 2 - Live“.
func (o *Options) IsMultiPartAlbum(path string) bool {
	name := strings.TrimSpace(albumClean.replaceAll(Base(path), " "))
	for _, prefix := range o.albumPrefixes {
		if rest, ok := cutPrefixFold(name, prefix); ok {
			number, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
			if parseInt(number) != nil {
				return true
			}
		}
	}
	return false
}

// AudioBookFile ist eine Datei eines Hörbuchs.
type AudioBookFile struct {
	Path, Container string
	Chapter, Part   *int
}

func (f *AudioBookFile) compare(other *AudioBookFile) int {
	return cmp.Or(comparePtr(f.Chapter, other.Chapter), comparePtr(f.Part, other.Part), strings.Compare(f.Path, other.Path))
}

// AudioBook ist ein Hörbuch aus einer oder mehreren Dateien.
type AudioBook struct {
	Name                     string
	Year                     *int
	Files, Extras, Alternate []*AudioBookFile
}

// ResolveAudioBookFile liest Kapitel und Teil aus dem Dateinamen; nil, wenn es keine Tondatei ist.
func (o *Options) ResolveAudioBookFile(path string) *AudioBookFile {
	name := Stem(path)
	if name == "" || !o.IsAudioFile(path) {
		return nil
	}
	f := &AudioBookFile{Path: path, Container: container(path)}
	for _, re := range o.bookParts {
		m, ok := re.match(name)
		if !ok {
			continue
		}
		if f.Chapter == nil {
			f.Chapter = parseInt(m.text("chapter"))
		}
		if f.Part == nil {
			f.Part = parseInt(m.text("part"))
		}
	}
	return f
}

// ParseAudioBookName trennt das Jahr vom Titel.
func (o *Options) ParseAudioBookName(name string) (title string, year *int) {
	for _, re := range o.bookNames {
		if m, ok := re.match(name); ok {
			if title == "" {
				title = m.text("name")
			}
			if year == nil {
				year = parseInt(m.text("year"))
			}
		}
	}
	if title == "" {
		title = name
	}
	return title, year
}

// GroupAudioBooks fasst Tondateien je Ordner zu Hörbüchern zusammen.
func (o *Options) GroupAudioBooks(paths []string) []*AudioBook {
	var dirs []string
	byDir := map[string][]*AudioBookFile{}
	for _, p := range paths {
		if f := o.ResolveAudioBookFile(p); f != nil {
			dir := Dir(p)
			if byDir[dir] == nil {
				dirs = append(dirs, dir)
			}
			byDir[dir] = append(byDir[dir], f)
		}
	}
	var out []*AudioBook
	for _, dir := range dirs {
		if dir != "" {
			out = append(out, o.audioBook(Base(dir), byDir[dir]))
			continue
		}
		for _, f := range byDir[dir] {
			out = append(out, o.audioBook(Stem(f.Path), []*AudioBookFile{f}))
		}
	}
	return out
}

// audioBook sortiert aus, was denselben Teil noch einmal enthält oder gar kein Teil ist.
func (o *Options) audioBook(name string, files []*AudioBookFile) *AudioBook {
	b := &AudioBook{}
	b.Name, b.Year = o.ParseAudioBookName(name)
	slices.SortStableFunc(files, (*AudioBookFile).compare)
	b.Files = files
	numbered := slices.ContainsFunc(files, func(f *AudioBookFile) bool { return f.Chapter != nil || f.Part != nil })
	for len(files) > 0 { // sortiert, also stehen gleiche Teile beieinander
		n := 1
		for n < len(files) && comparePtr(files[0].Chapter, files[n].Chapter) == 0 && comparePtr(files[0].Part, files[n].Part) == 0 {
			n++
		}
		group := slices.Clone(files[:n])
		files = files[n:]
		if group[0].Chapter == nil && group[0].Part == nil {
			if n > 1 || numbered {
				b.sortOut(group)
			}
		} else if n > 1 {
			byContainer(group)
			b.drop(group[1:], &b.Alternate)
		}
	}
	return b
}

// sortOut trennt Dateien ohne Nummer in andere Fassungen des Buchs und Beigaben.
func (b *AudioBook) sortOut(group []*AudioBookFile) {
	dotted := strings.ReplaceAll(b.Name, " ", ".")
	var alternate, extras []*AudioBookFile
	for _, f := range group {
		stem := Stem(f.Path)
		if strings.EqualFold(stem, "audiobook") || indexFold(stem, b.Name) >= 0 || indexFold(stem, dotted) >= 0 {
			alternate = append(alternate, f)
		} else {
			extras = append(extras, f)
		}
	}
	byContainer(extras)
	b.drop(extras, &b.Extras)
	if len(alternate) == 0 {
		return
	}
	byContainer(alternate)
	main := 0
	for _, want := range []string{"audiobook", b.Name} { // der Name des Buchs geht vor
		if i := slices.IndexFunc(alternate, func(f *AudioBookFile) bool { return strings.EqualFold(Stem(f.Path), want) }); i >= 0 {
			main = i
		}
	}
	b.drop(slices.Delete(alternate, main, main+1), &b.Alternate)
}

func (b *AudioBook) drop(files []*AudioBookFile, to *[]*AudioBookFile) {
	b.Files = slices.DeleteFunc(slices.Clone(b.Files), func(f *AudioBookFile) bool { return slices.Contains(files, f) })
	*to = append(*to, files...)
}

func byContainer(files []*AudioBookFile) {
	SortBy(files, false, func(f *AudioBookFile) string { return f.Path })
	SortBy(files, false, func(f *AudioBookFile) string { return f.Container })
}
