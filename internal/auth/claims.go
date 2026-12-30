package auth

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

func itoa(n int) string { return strconv.Itoa(n) }

// claim ist eine Angabe des Anbieters in der Form von .NET: Listen werden zu mehreren Angaben gleichen Namens, Objekte bleiben JSON-Text.
type claim struct{ name, value string }

func flattenClaims(obj map[string]json.RawMessage) (list []claim) {
	for _, name := range sortedKeys(obj) {
		var items []json.RawMessage
		if json.Unmarshal(obj[name], &items) != nil {
			items = []json.RawMessage{obj[name]}
		}
		for _, raw := range items {
			var s string
			if raw = bytes.TrimSpace(raw); bytes.Equal(raw, []byte("null")) {
				continue
			}
			if json.Unmarshal(raw, &s) != nil {
				s = string(raw)
			}
			list = append(list, claim{name, s})
		}
	}
	return list
}

// rolesIn liest die Rollen. path ist der Name der Angabe oder ein Weg durch verschachteltes JSON, etwa „realm_access.roles“; „\.“ steht
// für einen Punkt im Namen.
func rolesIn(path string, claims []claim) (roles []string) {
	const dot = "\x00"
	seg := strings.Split(strings.ReplaceAll(strings.TrimSpace(path), `\.`, dot), ".")
	for i := range seg {
		seg[i] = strings.ReplaceAll(seg[i], dot, ".")
	}
	if seg[0] == "" {
		return nil
	}
	for _, c := range claims {
		if c.name != seg[0] {
			continue
		}
		if len(seg) == 1 {
			roles = append(roles, c.value)
			continue
		}
		raw := json.RawMessage(c.value)
		for _, s := range seg[1:] {
			var obj map[string]json.RawMessage
			if json.Unmarshal(raw, &obj) != nil {
				obj = nil
			}
			raw = obj[s]
		}
		var list []string
		if json.Unmarshal(raw, &list) == nil {
			roles = append(roles, list...)
		}
	}
	return roles
}
