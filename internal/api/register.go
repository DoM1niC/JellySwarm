package api

// register verknüpft alle Operationen mit ihren Handlern. Jeder Bereich hat seine eigene Datei.
func (s *Server) register() {
	s.registerItems()    // items*.go: Listen, Einträge, Serien, Suche, Ansichten, Namen
	s.registerSessions() // sessions.go: Sitzungen, Wiedergabemeldungen, SyncPlay, WebSocket
	s.registerUsers()    // users.go: Benutzer, Anmeldung, Geräte, Schlüssel, Einrichtung
	s.registerImages()   // images.go: Bilder ausliefern und ändern
	s.registerEdit()     // edit.go: Metadaten ändern, identifizieren, Bibliotheken verwalten, Sammlungen, Wiedergabelisten
	s.registerPlayback() // playback.go: PlaybackInfo, Streams, Untertitel, Trickplay
	s.registerTracks()   // tracks*.go: Untertitel, Liedtexte, Vorschaukacheln, Abschnitte, Anhänge
	s.registerSystem()   // system.go: Einstellungen, Aufgaben, Protokolle, Sprachen, Live-TV
	s.registerRemote()   // remote.go: verbundene Server
	s.registerStats()    // stats.go: Wiedergabestatistik und Auslastung für die Verwaltung (admin.go)
	s.registerViewer()   // viewer.go: eigene Statistik, Zugänge und Beliebtes für alle Benutzer (Oberfläche unter /app)
	s.registerProblems() // reports.go: Problemmeldungen zu Titeln
}
