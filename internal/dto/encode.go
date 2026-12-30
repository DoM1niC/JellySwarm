package dto

import (
	"encoding"
	"encoding/base64"
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Encode schreibt v als JSON, wahlweise mit camelCase-Feldnamen (Accept: …;profile="CamelCase"). Schlüssel von Maps bleiben wie im Original unverändert.
func Encode(v any, camel bool) ([]byte, error) {
	return appendJSON(make([]byte, 0, 1024), reflect.ValueOf(v), camel)
}

type outField struct {
	index         int
	path          []int // statt index bei Feldern eingebetteter Strukturen
	name          string
	pascal, camel string // samt Anführungszeichen und Doppelpunkt
	omitZero      bool
	single        bool
	zero          func(reflect.Value) bool
}

var (
	outFields       sync.Map // reflect.Type → []outField
	jsonMarshaler   = reflect.TypeFor[json.Marshaler]()
	textMarshaler   = reflect.TypeFor[encoding.TextMarshaler]()
	typeRawMessage  = reflect.TypeFor[json.RawMessage]()
	typeID          = reflect.TypeFor[ID]()
	typeIsZeroer    = reflect.TypeFor[interface{ IsZero() bool }]()
	typeEnumStrings = reflect.TypeFor[interface{ Values() []string }]()
)

func fieldsOut(t reflect.Type) []outField {
	if l, ok := outFields.Load(t); ok {
		return l.([]outField)
	}
	var l []outField
	for i := range t.NumField() {
		f := t.Field(i)
		tag, _ := f.Tag.Lookup("json")
		if !f.IsExported() || tag == "-" {
			continue
		}
		name, opt, _ := strings.Cut(tag, ",")
		// Eingebettetes erscheint wie in encoding/json auf derselben Ebene; bei gleichen Namen gilt das äußere Feld.
		if f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct && !f.Type.Implements(jsonMarshaler) && !f.Type.Implements(textMarshaler) {
			for _, a := range fieldsOut(f.Type) {
				if a.path == nil {
					a.path = []int{a.index}
				}
				a.path = append([]int{i}, a.path...)
				l = append(l, a)
			}
			continue
		}
		if name == "" {
			name = f.Name
		}
		a := outField{index: i, name: name, pascal: strconv.Quote(name) + ":", camel: strconv.Quote(camelCase(name)) + ":", single: f.Tag.Get("net") == "float"}
		switch {
		case strings.Contains(opt, "omitzero"):
			a.omitZero = true
			if a.zero = reflect.Value.IsZero; f.Type.Kind() != reflect.Pointer && f.Type.Implements(typeIsZeroer) {
				a.zero = func(v reflect.Value) bool { return v.Interface().(interface{ IsZero() bool }).IsZero() }
			}
		case strings.Contains(opt, "omitempty"):
			a.omitZero = true
			a.zero = func(v reflect.Value) bool {
				if k := v.Kind(); k == reflect.Slice || k == reflect.Map {
					return v.Len() == 0
				}
				return v.Kind() != reflect.Struct && v.IsZero()
			}
		}
		l = append(l, a)
	}
	l = slices.DeleteFunc(l, func(a outField) bool {
		return slices.ContainsFunc(l, func(o outField) bool { return o.name == a.name && len(o.path) < len(a.path) })
	})
	outFields.Store(t, l)
	return l
}

// camelCase entspricht JsonNamingPolicy.CamelCase.
func camelCase(s string) string {
	r := []rune(s)
	for i := range r {
		if i == 1 && !unicode.IsUpper(r[1]) || i > 0 && i+1 < len(r) && !unicode.IsUpper(r[i+1]) {
			break
		}
		r[i] = unicode.ToLower(r[i])
	}
	return string(r)
}

func appendJSON(b []byte, v reflect.Value, camel bool) ([]byte, error) {
	if !v.IsValid() {
		return append(b, "null"...), nil
	}
	t := v.Type()
	switch t {
	case typeID:
		return append(append(append(b, '"'), v.Interface().(ID).String()...), '"'), nil
	case typeRawMessage:
		if v.Len() == 0 {
			return append(b, "null"...), nil
		}
		return append(b, v.Bytes()...), nil
	}
	k := v.Kind()
	if k == reflect.Pointer || k == reflect.Interface {
		if v.IsNil() {
			return append(b, "null"...), nil
		}
		// JsonNullableGuidConverter: eine vorhandene, aber leere ID wird null.
		if id, ok := v.Interface().(*ID); ok && id.IsEmpty() {
			return append(b, "null"...), nil
		}
		return appendJSON(b, v.Elem(), camel)
	}
	if k == reflect.String {
		s := v.String()
		if s == "" && t.Implements(typeEnumStrings) {
			s = v.Interface().(interface{ Values() []string }).Values()[0]
		}
		return appendString(b, s), nil
	}
	if k != reflect.Slice && t.Implements(jsonMarshaler) {
		x, err := v.Interface().(json.Marshaler).MarshalJSON()
		return append(b, x...), err
	}
	if k != reflect.Slice && t.Implements(textMarshaler) {
		x, err := v.Interface().(encoding.TextMarshaler).MarshalText()
		return appendString(b, string(x)), err
	}
	var err error
	switch k {
	case reflect.Bool:
		return strconv.AppendBool(b, v.Bool()), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.AppendInt(b, v.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.AppendUint(b, v.Uint(), 10), nil
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return append(b, "null"...), nil
		}
		return strconv.AppendFloat(b, f, 'g', -1, t.Bits()), nil
	case reflect.Struct:
		b = append(b, '{')
		erster := true
		for _, f := range fieldsOut(t) {
			var w reflect.Value
			if f.path == nil {
				w = v.Field(f.index)
			} else {
				w = v.FieldByIndex(f.path)
			}
			if f.omitZero && f.zero(w) {
				continue
			}
			if !erster {
				b = append(b, ',')
			}
			erster = false
			if camel {
				b = append(b, f.camel...)
			} else {
				b = append(b, f.pascal...)
			}
			if f.single {
				if w.Kind() == reflect.Pointer && !w.IsNil() {
					w = w.Elem()
				}
				if w.Kind() == reflect.Float64 {
					b = strconv.AppendFloat(b, float64(float32(w.Float())), 'g', -1, 32)
					continue
				}
			}
			if b, err = appendJSON(b, w, camel); err != nil {
				return b, err
			}
		}
		return append(b, '}'), nil
	case reflect.Slice, reflect.Array:
		if k == reflect.Slice && v.IsNil() {
			if strings.HasPrefix(t.Name(), "List[") {
				return append(b, "[]"...), nil
			}
			return append(b, "null"...), nil
		}
		if k == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			b = append(b, '"')
			b = base64.StdEncoding.AppendEncode(b, v.Bytes())
			return append(b, '"'), nil
		}
		b = append(b, '[')
		for i := range v.Len() {
			if i > 0 {
				b = append(b, ',')
			}
			if b, err = appendJSON(b, v.Index(i), camel); err != nil {
				return b, err
			}
		}
		return append(b, ']'), nil
	case reflect.Map:
		if v.IsNil() {
			return append(b, "null"...), nil
		}
		type paar struct {
			k string
			v reflect.Value
		}
		l := make([]paar, 0, v.Len())
		for it := v.MapRange(); it.Next(); {
			var name string
			if m, ok := it.Key().Interface().(encoding.TextMarshaler); ok {
				x, err := m.MarshalText()
				if err != nil {
					return b, err
				}
				name = string(x)
			} else if it.Key().Kind() == reflect.String {
				name = it.Key().String()
			} else {
				name = strconv.FormatInt(it.Key().Int(), 10)
			}
			l = append(l, paar{name, it.Value()})
		}
		slices.SortFunc(l, func(a, b paar) int { return strings.Compare(a.k, b.k) })
		b = append(b, '{')
		for i, p := range l {
			if i > 0 {
				b = append(b, ',')
			}
			b = append(appendString(b, p.k), ':')
			if b, err = appendJSON(b, p.v, camel); err != nil {
				return b, err
			}
		}
		return append(b, '}'), nil
	}
	x, err := json.Marshal(v.Interface())
	return append(b, x...), err
}

func appendString(b []byte, s string) []byte {
	const hex = "0123456789abcdef"
	b = append(b, '"')
	start := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c >= 0x20 && c != '"' && c != '\\' && c < utf8.RuneSelf {
			i++
			continue
		}
		if c < utf8.RuneSelf {
			b = append(b, s[start:i]...)
			switch c {
			case '"', '\\':
				b = append(b, '\\', c)
			case '\n':
				b = append(b, '\\', 'n')
			case '\r':
				b = append(b, '\\', 'r')
			case '\t':
				b = append(b, '\\', 't')
			default:
				b = append(b, '\\', 'u', '0', '0', hex[c>>4], hex[c&15])
			}
			i++
			start = i
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 || r == 0x2028 || r == 0x2029 {
			b = append(b, s[start:i]...)
			if n == 1 {
				b = append(b, `\ufffd`...)
			} else {
				b = append(b, `\u202`...)
				b = append(b, hex[r&15])
			}
			i += n
			start = i
			continue
		}
		i += n
	}
	return append(append(b, s[start:]...), '"')
}
