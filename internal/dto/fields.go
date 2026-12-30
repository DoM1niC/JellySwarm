package dto

import (
	"reflect"
	"strings"
	"sync"
)

var fieldCache sync.Map

// FieldsOf ordnet die kleingeschriebenen JSON-Namen eines Structs den Feldnummern zu.
func FieldsOf(t reflect.Type) map[string]int {
	if m, ok := fieldCache.Load(t); ok {
		return m.(map[string]int)
	}
	m := make(map[string]int, t.NumField())
	for i := range t.NumField() {
		m[strings.ToLower(JSONName(t.Field(i)))] = i
	}
	fieldCache.Store(t, m)
	return m
}

// JSONName liefert den Namen eines Feldes in der API.
func JSONName(f reflect.StructField) string {
	n, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if n == "" {
		return f.Name
	}
	return n
}
