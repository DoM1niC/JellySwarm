// Package config liest und schreibt die Einstellungen von Jellyfin 12.4 (XML) und die Bibliotheksordner.
package config

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Das Format ist das von .NETs XmlSerializer: Elementname = Feldname der API, Listeneinträge heißen wie ihr Typ, fehlende Elemente
// behalten den Vorgabewert. Elemente, die dieses Programm nicht kennt, bleiben beim Schreiben unverändert erhalten.

const (
	maxSize  = 16 << 20
	maxDepth = 32
	xsi      = "http://www.w3.org/2001/XMLSchema-instance"
)

type node struct {
	name, text, raw string
	null            bool
	fremd           bool // nur Vorlage für die Reihenfolge: an dieser Stelle der Liste kann früher etwas anderes gestanden haben
	kids            []*node
}

func parse(data []byte) (*node, error) {
	if len(data) > maxSize {
		return nil, errors.New("Datei zu groß")
	}
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	d := xml.NewDecoder(bytes.NewReader(data))
	type offen struct {
		*node
		start int64
	}
	var root *node
	var stapel []offen
	for {
		start := d.InputOffset()
		t, err := d.Token()
		if err == io.EOF && root != nil {
			return root, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := t.(type) {
		case xml.StartElement:
			n := &node{name: t.Name.Local}
			for _, a := range t.Attr {
				n.null = n.null || a.Name.Space == xsi && a.Name.Local == "nil" && a.Value == "true"
			}
			if len(stapel) >= maxDepth {
				return nil, errors.New("zu tief verschachtelt")
			}
			if len(stapel) > 0 {
				p := stapel[len(stapel)-1]
				p.kids = append(p.kids, n)
			} else if root == nil {
				root = n
			}
			stapel = append(stapel, offen{n, start})
		case xml.CharData:
			if len(stapel) > 0 {
				stapel[len(stapel)-1].text += string(t)
			}
		case xml.EndElement:
			o := stapel[len(stapel)-1]
			stapel = stapel[:len(stapel)-1]
			o.raw = string(data[o.start:d.InputOffset()])
		}
	}
}

// Unmarshal liest XML in ziel (Zeiger auf einen Struct mit Vorgabewerten). Unbrauchbare Einzelwerte werden übergangen.
func Unmarshal(data []byte, ziel any) error {
	n, err := parse(data)
	if err != nil {
		return err
	}
	read(n, reflect.ValueOf(ziel).Elem())
	return nil
}

func read(n *node, v reflect.Value) {
	text := strings.TrimSpace(n.text)
	switch v.Kind() {
	case reflect.Pointer:
		if n.null {
			v.SetZero()
			return
		}
		neu := reflect.New(v.Type().Elem())
		if !v.IsNil() {
			neu.Elem().Set(v.Elem())
		}
		read(n, neu.Elem())
		v.Set(neu)
	case reflect.Struct:
		felder := dto.FieldsOf(v.Type())
		for _, k := range n.kids {
			if i, ok := felder[strings.ToLower(k.name)]; ok {
				read(k, v.Field(i))
			}
		}
	case reflect.Slice:
		if n.null {
			v.SetZero()
			return
		}
		l := reflect.MakeSlice(v.Type(), 0, len(n.kids))
		for _, k := range n.kids {
			e := reflect.New(v.Type().Elem()).Elem()
			if e.Kind() == reflect.Struct {
				dto.SetDefaults(e)
			}
			read(k, e)
			l = reflect.Append(l, e)
		}
		v.Set(l)
	case reflect.String:
		if e, ok := v.Interface().(interface{ Values() []string }); ok {
			for _, w := range e.Values() {
				if strings.EqualFold(w, text) {
					v.SetString(w)
				}
			}
			return
		}
		v.SetString(n.text)
	case reflect.Bool:
		if b, err := strconv.ParseBool(text); err == nil {
			v.SetBool(b)
		}
	case reflect.Int, reflect.Int32, reflect.Int64:
		if i, err := strconv.ParseInt(text, 10, 64); err == nil {
			v.SetInt(i)
		}
	case reflect.Float32, reflect.Float64:
		if f, err := strconv.ParseFloat(text, 64); err == nil {
			v.SetFloat(f)
		}
	}
}

// Marshal schreibt wert als XML. bisher ist der alte Dateiinhalt (Reihenfolge und unbekannte Elemente bleiben erhalten),
// vorgabe ein Struct gleichen Typs mit den Vorgabewerten.
func Marshal(wert, vorgabe any, bisher []byte) []byte {
	v, d := reflect.Indirect(reflect.ValueOf(wert)), reflect.Indirect(reflect.ValueOf(vorgabe))
	alt, err := parse(bisher)
	if err != nil {
		alt = nil
	}
	var b bytes.Buffer
	b.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n")
	name := v.Type().Name()
	fmt.Fprintf(&b, "<%s xmlns:xsi=%q xmlns:xsd=\"http://www.w3.org/2001/XMLSchema\">\n", name, xsi)
	writeFields(&b, v, d, alt, 1)
	fmt.Fprintf(&b, "</%s>", name)
	return b.Bytes()
}

func writeFields(b *bytes.Buffer, v, d reflect.Value, alt *node, tiefe int) {
	felder := dto.FieldsOf(v.Type())
	fertig := make([]bool, v.NumField())
	feld := func(i int, a *node) {
		if fertig[i] {
			return
		}
		fertig[i] = true
		f := v.Type().Field(i)
		dv := reflect.Value{}
		if d.IsValid() {
			dv = d.Field(i)
		}
		write(b, dto.JSONName(f), v.Field(i), dv, strings.Contains(f.Tag.Get("json"), "omitzero"), a, tiefe)
	}
	if alt != nil {
		for _, k := range alt.kids {
			if i, ok := felder[strings.ToLower(k.name)]; ok {
				feld(i, k)
			} else if !alt.fremd {
				b.WriteString(strings.Repeat("  ", tiefe) + k.raw + "\n")
			}
		}
	}
	for i := range fertig {
		feld(i, nil)
	}
}

func write(b *bytes.Buffer, name string, v, d reflect.Value, leerIstNull bool, alt *node, tiefe int) {
	ein := strings.Repeat("  ", tiefe)
	auf := ein + "<" + name + ">"
	zu := "</" + name + ">\n"
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			if v.Type().Elem().Kind() != reflect.Struct {
				b.WriteString(ein + "<" + name + " xsi:nil=\"true\" />\n")
			}
			return
		}
		write(b, name, v.Elem(), reflect.Value{}, false, alt, tiefe)
	case reflect.Struct:
		b.WriteString(auf + "\n")
		writeFields(b, v, d, alt, tiefe+1)
		b.WriteString(ein + zu)
	case reflect.Slice:
		if v.IsNil() && leerIstNull && (!d.IsValid() || d.IsNil()) {
			return
		}
		if v.Len() == 0 {
			b.WriteString(ein + "<" + name + " />\n")
			return
		}
		b.WriteString(auf + "\n")
		for i := range v.Len() {
			var a *node
			if alt != nil && i < len(alt.kids) {
				a = &node{kids: alt.kids[i].kids, fremd: true}
			}
			write(b, itemName(v.Type().Elem()), v.Index(i), reflect.Value{}, true, a, tiefe+1)
		}
		b.WriteString(ein + zu)
	case reflect.String:
		t := v.String()
		if t == "" {
			if !leerIstNull || d.IsValid() && d.String() != "" || alt != nil {
				b.WriteString(ein + "<" + name + " />\n")
			}
			return
		}
		b.WriteString(auf)
		b.WriteString(escape(t))
		b.WriteString(zu)
	case reflect.Bool:
		b.WriteString(auf + strconv.FormatBool(v.Bool()) + zu)
	case reflect.Int, reflect.Int32, reflect.Int64:
		b.WriteString(auf + strconv.FormatInt(v.Int(), 10) + zu)
	case reflect.Float32, reflect.Float64:
		b.WriteString(auf + strconv.FormatFloat(v.Float(), 'g', -1, 64) + zu)
	}
}

// itemName ist der Elementname eines Listeneintrags.
func itemName(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Int, reflect.Int32:
		return "int"
	case reflect.Int64:
		return "long"
	case reflect.Float64:
		return "double"
	case reflect.Bool:
		return "boolean"
	}
	if t.PkgPath() == "" {
		return t.String()
	}
	return t.Name()
}

// escape maskiert wie .NET; Zeichen, die XML nicht kennt, fallen weg.
func escape(t string) string {
	t = strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0xFFFE || r == 0xFFFF {
			return -1
		}
		return r
	}, t)
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\r", "&#xD;").Replace(t)
}
