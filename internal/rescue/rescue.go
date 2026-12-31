// Package rescue fängt Abstürze in Hintergrundarbeit ab: Eine Panik in einer eigenen Goroutine beendet sonst den ganzen Server und damit jede
// Wiedergabe. Bei Anfragen übernimmt das der HTTP-Dienst, aber nicht für Goroutinen, die sie selbst starten.
package rescue

import (
	"fmt"
	"log/slog"
	"runtime/debug"
)

// Log protokolliert eine Panik samt Stapel, danach endet die Funktion geordnet. Es gehört unmittelbar hinter defer und hinter alles, was Sperren und
// Plätze freigibt; at sagt, wobei es geschah. Ohne log gilt slog.Default.
func Log(log *slog.Logger, at string) {
	if x := recover(); x != nil {
		report(log, at, x)
	}
}

// Error ist Log für Funktionen, auf deren Ergebnis jemand wartet: Er bekommt einen Fehler.
func Error(log *slog.Logger, at string, err *error) {
	if x := recover(); x != nil {
		report(log, at, x)
		*err = fmt.Errorf("Absturz bei %s: %v", at, x)
	}
}

// Do führt einen Durchgang einer Schleife aus, die auch nach einer Panik weiterlaufen soll.
func Do(log *slog.Logger, at string, f func()) {
	defer Log(log, at)
	f()
}

// Call ist Do für Arbeit mit Ergebnis.
func Call(log *slog.Logger, at string, f func() error) (err error) {
	defer Error(log, at, &err)
	return f()
}

func report(log *slog.Logger, at string, x any) {
	if log == nil {
		log = slog.Default()
	}
	log.Error("Absturz", "bei", at, "fehler", x, "stapel", string(debug.Stack()))
}
