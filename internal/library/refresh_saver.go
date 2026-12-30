package library

import "git.3dns.eu/3DNS/instant-server/internal/metadata/local"

// imageSaver legt Bilder dort ab, wo Einstellungen und Bibliothek es vorsehen.
func (s *Service) imageSaver() *local.ImageSaver {
	return &local.ImageSaver{InternalPath: s.Config.Metadata(), Convention: s.Config.Server().ImageSavingConvention,
		ExtraThumbs: s.Config.Nfo().EnableExtraThumbsDuplication, Watch: func(path string) func() { return s.PauseWatch(path) }}
}
