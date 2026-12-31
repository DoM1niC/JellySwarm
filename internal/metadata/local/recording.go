package local

import "strings"

// Field ist ein einfaches Element einer NFO-Datei.
type Field struct{ Name, Value string }

// SimpleNfo schreibt eine NFO-Datei nur aus einfachen Elementen, wie sie Aufnahmen aus dem Live-TV bekommen.
func SimpleNfo(root string, fields []Field) []byte {
	w := newXMLWriter(root)
	for _, f := range fields {
		w.element(f.Name, f.Value)
	}
	w.end()
	return []byte(w.b.String())
}

// DateLayout übersetzt ein .NET-Datumsformat aus der Konfiguration in das von Go.
func DateLayout(format string) string { return dateLayout(format) }

// PlainText entfernt HTML aus einer Beschreibung, so wie es in NFO-Dateien üblich ist.
func PlainText(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(htmlTag.ReplaceAllString(s, "")), "&quot;", "'")
}
