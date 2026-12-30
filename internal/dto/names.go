package dto

import (
	"slices"
	"strings"
	"unicode"
)

// PersonName räumt einen Anzeigenamen aus einem Verzeichnis auf; leer, wenn er nichts über username hinaus sagt. Wer dort nur einen Namen hat,
// steht oft mit gleichem Vor- und Nachnamen („Alex Alex“) oder mit dem Benutzernamen als Nachnamen („Alex alex93“). Letzterer muss genau
// übereinstimmen, damit „Max Mustermann“ mit dem Benutzernamen „mustermann“ seinen Nachnamen behält.
func PersonName(name, username string) string {
	w := strings.FieldsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) })
	if n := len(w); n > 1 && w[n-1] == username {
		w = w[:n-1]
	}
	if n := len(w) / 2; n > 0 && len(w) == 2*n && slices.EqualFunc(w[:n], w[n:], strings.EqualFold) {
		w = w[:n]
	}
	w = slices.CompactFunc(w, strings.EqualFold) // „Alex Alex Muster“
	name = strings.Join(w, " ")
	if r := []rune(name); len(r) > 100 {
		name = strings.TrimSpace(string(r[:100]))
	}
	if name == username {
		return ""
	}
	return name
}
