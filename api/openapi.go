// Package openapi enthält die Schnittstellenbeschreibung von Jellyfin 12.4, aus der auch die Wege und Typen erzeugt sind.
package openapi

import _ "embed"

// JSON ist die Beschreibung, wie sie der Originalserver unter /api-docs/openapi.json ausliefert.
//
//go:embed jellyfin-openapi-12.4.json
var JSON []byte
