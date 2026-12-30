// Package library hält die Bibliothek aktuell: Ordner einlesen, Metadaten und Bilder holen, Einträge ändern und löschen.
//
// Aufteilung: scan.go gleicht Dateien mit der Datenbank ab, refresh.go führt Metadaten und Bilder zusammen, analyze.go wertet Mediendateien aus.
package library

import (
	"log/slog"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/event"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/metadata/online"
	"git.3dns.eu/3DNS/instant-server/internal/probe"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// Deps sind die Dienste, die die Bibliothek braucht.
type Deps struct {
	Config *config.Manager
	Store  *store.Store
	Bus    *event.Bus
	Probe  *probe.Service
	Online *online.Set
	Images *images.Processor
	Log    *slog.Logger
}

// Service ist der LibraryManager und ProviderManager des Originals.
type Service struct {
	Deps
	scanner  scanner
	metadata refresher
	media    analyzer
}

// New legt den Dienst an.
func New(d Deps) *Service {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	s := &Service{Deps: d}
	s.scanner.init(s)
	s.metadata.init(s)
	s.media.init(s)
	return s
}

// Close hält Ordnerüberwachung und Warteschlangen an und wartet auf laufende Arbeiten.
func (s *Service) Close() {
	s.scanner.close()
	s.metadata.close()
	s.media.close()
}

// RefreshOptions entspricht MetadataRefreshOptions.
type RefreshOptions struct {
	Metadata, Images    dto.MetadataRefreshMode
	ReplaceAllMetadata  bool
	ReplaceAllImages    bool
	ReplaceImages       []dto.ImageType
	RegenerateTrickplay bool
	RemoveOldMetadata   bool
	ForceSave           bool
	Automated           bool                    // nicht von Hand ausgelöst
	Recursive           bool                    // auch alle Einträge darunter
	New                 bool                    // Eintrag ist gerade erst entstanden
	Identify            *dto.RemoteSearchResult // Auswahl aus „Identifizieren“
	EnableRemoteContent *bool                   // nil = nach den Bibliotheksoptionen
	changedFile         bool                    // Mediendatei hat sich geändert
	series, season      *store.Item             // schon geladene Eltern einer Folge
	options             *dto.LibraryOptions
	inside              bool // nur den Inhalt, der Ordner selbst ist schon fertig
}

// DeleteOptions sagt, was beim Löschen mit den Dateien geschieht.
type DeleteOptions struct{ Files, KeepChildren bool }

// Library ist eine Bibliothek: der Eintrag (CollectionFolder) und ihr Ordner unter root/default.
type Library struct {
	Item *store.Item
	config.Library
}
