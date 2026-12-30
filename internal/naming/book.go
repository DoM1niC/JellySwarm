package naming

import "strings"

// Book ist, was der Dateiname eines Buchs verrät. Bei Comics ist Volume der Band und Index das Kapitel.
type Book struct {
	Name, Series        string
	Index, Volume, Year *int
}

var (
	bookNames = []*regex{
		// Serie (Jahr) #Nummer (of Anzahl) (Jahr), nur Serie und Nummer sind Pflicht
		mustRegex(`^(?<seriesName>.+?)((\s\((?<seriesYear>[0-9]{4})\))?)\s#(?<index>[0-9]+)(?:\.0)?((\s\(of\s(?<count>[0-9]+)\))?)((\s\((?<year>[0-9]{4})\))?)$`, false),
		mustRegex(`^(?<name>.+?)\s\((?<seriesName>.+?),\s#(?<index>[0-9]+)\)(?:\.0)?((\s\((?<year>[0-9]{4})\))?)$`, false),
		mustRegex(`^(?<index>[0-9]+)(?:\.0)?\s\-\s(?<name>.+?)((\s\((?<year>[0-9]{4})\))?)$`, false),
		mustRegex(`(?<name>.*)\((?<year>[0-9]{4})\)`, false),
		mustRegex(`(?<name>.*)`, false),
	}
	comicRegex = mustRegex(`^(?<name>.+?)(\sv(?<volume>[0-9]+))?(\sc(?<chapter>[0-9]+))?$`, false)
)

// ParseBook liest den Dateinamen eines Buchs (ohne Endung).
func ParseBook(name string) (b Book) {
	for _, re := range bookNames {
		m, ok := re.match(name)
		if !ok {
			continue
		}
		b.Name = strings.TrimSpace(m.text("name"))
		if c, ok := comicRegex.match(b.Name); ok {
			b.Volume, b.Index = parseInt(c.text("volume")), parseInt(c.text("chapter"))
		}
		if n := parseInt(m.text("index")); n != nil {
			b.Index = n
		}
		b.Year = parseInt(m.text("year"))
		b.Series = strings.TrimSpace(m.text("seriesName"))
		break
	}
	return b
}
