package naming

import (
	"fmt"
	"testing"
)

// BenchmarkScan liest je Durchlauf eine typische Datei jeder Art; so viel kostet eine Datei beim Scan.
func BenchmarkScan(b *testing.B) {
	o := Default()
	b.Run("Film", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; b.Loop(); i++ {
			o.ResolveVideo(fmt.Sprintf("/medien/Filme/Ein Film %d (1999)/Ein Film %d (1999) - 1080p BluRay x264.mkv", i, i), false, true, "/medien/Filme")
		}
	})
	b.Run("Folge", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; b.Loop(); i++ {
			o.ParseEpisode(fmt.Sprintf("/medien/Serien/Eine Serie (2008)/Season 01/Eine Serie - S01E%02d - Titel der Folge.mkv", i%90), false, EpisodeFilter{})
		}
	})
	b.Run("Ohne Treffer", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			o.ParseEpisode("/medien/Serien/Eine Serie/Specials/Making Of und noch ein langer Titel ohne jede Zahl.mkv", false, EpisodeFilter{})
		}
	})
}
