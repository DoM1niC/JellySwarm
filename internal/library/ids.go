package library

import (
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"git.3dns.eu/3DNS/instant-server/internal/config"
	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

// lowerInvariant ist ToLowerInvariant: Zeichen für Zeichen, das türkische İ bleibt.
func lowerInvariant(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 'İ' {
			return r
		}
		return unicode.ToLower(r)
	}, s)
}

func itemID(c *config.Manager, kind store.Kind, key string, klein bool) dto.ID {
	if r, ok := strings.CutPrefix(key, c.Program); ok && c.Program != "" {
		key = strings.ReplaceAll(strings.TrimLeft(r, `/\`), "/", `\`)
	}
	if klein {
		key = lowerInvariant(key)
	}
	return dto.MD5ID(store.TypeName(kind) + key)
}

// ItemID ist GetNewItemId: die Kennung eines Eintrags aus Art und Pfad. Pfade unterhalb des Datenordners zählen ab dort.
func ItemID(c *config.Manager, kind store.Kind, key string) dto.ID {
	return itemID(c, kind, key, !c.Server().EnableCaseSensitiveItemIds)
}

// NameID ist die Kennung einer Person, eines Genres, Studios, Jahres oder Künstlers.
func NameID(c *config.Manager, kind store.Kind, name string) dto.ID {
	k := c.Server()
	return itemID(c, kind, NamePath(c, kind, name), k.EnableNormalizedItemByNameIds || !k.EnableCaseSensitiveItemIds)
}

var nameFolders = map[store.Kind]string{
	dto.BaseItemKindPerson: "People", dto.BaseItemKindGenre: "Genre", dto.BaseItemKindMusicGenre: "MusicGenre",
	dto.BaseItemKindStudio: "Studio", dto.BaseItemKindYear: "Year", dto.BaseItemKindMusicArtist: "artists",
}

// NamePath ist der Ordner eines benannten Eintrags im Metadaten-Ordner.
func NamePath(c *config.Manager, kind store.Kind, name string) string {
	n := nameFolder(name)
	d := filepath.Join(c.Metadata(), nameFolders[kind])
	if kind == dto.BaseItemKindPerson {
		for _, r := range n {
			if r <= 0xFFFF && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
				d += "/" + string(r)
				break
			}
		}
	}
	return d + "/" + n
}

// nameFolder ist GetItemByNameFolderName; höchstens 128 Bytes, längere Namen enden mit einer Prüfsumme.
func nameFolder(name string) string {
	const grenze = 128
	n := strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`"<>|:*?\/`, r) {
			return ' '
		}
		return r
	}, name)
	n = strings.TrimRight(strings.TrimSpace(n), ".")
	if len(n) <= grenze {
		return n
	}
	ende := "-" + dto.MD5ID(n).String()
	rest := grenze - len(ende)
	for rest > 0 && !utf8.RuneStart(n[rest]) {
		rest--
	}
	return strings.TrimRight(strings.TrimRightFunc(n[:rest], unicode.IsSpace), ".") + ende
}
