package auth

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Die Einstellungen der Plugins liegen als XML vor, wie .NETs XmlSerializer es schreibt. Gelesen und geschrieben wird über Reflexion:
// Elementname = Feldname (oder Kennung `cfg:"Name"`), Listeneinträge heißen <string> oder wie in `item:"…"`, Zuordnungen haben die Form
// der SerializableDictionary des SSO-Plugins. Unbekannte Elemente landen unverändert in Unknown und werden wieder ausgegeben.
// `cfg:",omit"` lässt leere Texte weg (im Original null); sonst sind sie <Name />, damit nicht wieder der Vorgabewert gilt.

// Unknown sind Elemente, die dieses Programm nicht kennt, im Wortlaut.
type Unknown []string

const (
	xmlMaxSize  = 16 << 20
	xmlMaxDepth = 32
	xsiSpace    = "http://www.w3.org/2001/XMLSchema-instance"
	xmlRoot     = "PluginConfiguration"
)

type xmlNode struct {
	name, text, raw string
	isNil           bool
	kids            []*xmlNode
}

func parseXML(data []byte) (*xmlNode, error) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	d := xml.NewDecoder(bytes.NewReader(data))
	var root *xmlNode
	type open struct {
		*xmlNode
		start int64
	}
	var stack []open
	for {
		start := d.InputOffset()
		tok, err := d.Token()
		if err == io.EOF && root != nil {
			return root, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &xmlNode{name: t.Name.Local}
			for _, a := range t.Attr {
				n.isNil = n.isNil || a.Name.Space == xsiSpace && a.Name.Local == "nil" && a.Value == "true"
			}
			if len(stack) == xmlMaxDepth {
				return nil, errors.New("zu tief verschachtelt")
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.kids = append(p.kids, n)
			} else if root == nil {
				root = n
			}
			stack = append(stack, open{n, start})
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text += string(t)
			}
		case xml.EndElement:
			top := stack[len(stack)-1]
			top.raw = string(data[top.start:d.InputOffset()])
			stack = stack[:len(stack)-1]
		}
	}
}

var (
	unknownType = reflect.TypeFor[Unknown]()
	idType      = reflect.TypeFor[dto.ID]()
)

type xmlField struct {
	index      int
	name, item string
	omit       bool
}

func xmlFields(t reflect.Type) (fields []xmlField, unknown int) {
	unknown = -1
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Type == unknownType {
			unknown = i
			continue
		}
		name, opt, _ := strings.Cut(f.Tag.Get("cfg"), ",")
		if name == "" {
			name = f.Name
		}
		fields = append(fields, xmlField{i, name, f.Tag.Get("item"), opt == "omit"})
	}
	return fields, unknown
}

func decodeStruct(n *xmlNode, v reflect.Value) error {
	fields, unknown := xmlFields(v.Type())
	for _, k := range n.kids {
		i := slices.IndexFunc(fields, func(f xmlField) bool { return f.name == k.name })
		if i < 0 {
			if unknown >= 0 {
				u := v.Field(unknown)
				u.Set(reflect.Append(u, reflect.ValueOf(k.raw)))
			}
			continue
		}
		if err := decodeValue(k, v.Field(fields[i].index), fields[i].item); err != nil {
			return fmt.Errorf("%s: %w", k.name, err)
		}
	}
	return nil
}

func decodeValue(n *xmlNode, v reflect.Value, item string) error {
	text := strings.TrimSpace(n.text)
	switch {
	case n.isNil:
		v.SetZero()
		return nil
	case v.Type() == idType:
		return v.Addr().Interface().(*dto.ID).UnmarshalText([]byte(text))
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(n.text)
	case reflect.Bool:
		b, err := strconv.ParseBool(text)
		v.SetBool(b)
		return err
	case reflect.Int:
		i, err := strconv.Atoi(text)
		v.SetInt(int64(i))
		return err
	case reflect.Pointer:
		p := reflect.New(v.Type().Elem())
		v.Set(p)
		return decodeValue(n, p.Elem(), item)
	case reflect.Struct:
		return decodeStruct(n, v)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 0, len(n.kids)))
		for _, k := range n.kids {
			if k.name != itemName(item) {
				continue
			}
			e := reflect.New(v.Type().Elem()).Elem()
			if err := decodeValue(k, e, ""); err != nil {
				return err
			}
			v.Set(reflect.Append(v, e))
		}
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		for _, k := range n.kids {
			key, value := k.child("key").child(""), k.child("value").child("")
			if key == nil || value == nil {
				return errors.New("unvollständiger Eintrag")
			}
			e := reflect.New(v.Type().Elem()).Elem()
			if err := decodeValue(value, e, ""); err != nil {
				return fmt.Errorf("%s: %w", key.text, err)
			}
			v.SetMapIndex(reflect.ValueOf(key.text), e)
		}
	default:
		return fmt.Errorf("Typ %s nicht vorgesehen", v.Type())
	}
	return nil
}

// child liefert das erste Kind mit diesem Namen; "" nimmt jedes.
func (n *xmlNode) child(name string) *xmlNode {
	if n != nil {
		for _, k := range n.kids {
			if name == "" || k.name == name {
				return k
			}
		}
	}
	return nil
}

func itemName(item string) string {
	if item == "" {
		return "string"
	}
	return item
}

type xmlWriter struct {
	bytes.Buffer
	depth int
}

func (w *xmlWriter) line(s string) { w.WriteString("\n" + strings.Repeat("  ", w.depth) + s) }

func (w *xmlWriter) group(name string, empty bool, body func()) {
	if empty {
		w.line("<" + name + " />")
		return
	}
	w.line("<" + name + ">")
	w.depth++
	body()
	w.depth--
	w.line("</" + name + ">")
}

func (w *xmlWriter) leaf(name, text string) {
	if text == "" {
		w.line("<" + name + " />")
		return
	}
	w.line("<" + name + ">")
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(text))
	_, _ = plainText.WriteString(w, b.String())
	w.WriteString("</" + name + ">")
}

// plainText nimmt zurück, was .NET im Text nicht maskiert; so bleibt die Datei Zeichen für Zeichen gleich.
var plainText = strings.NewReplacer("&#34;", `"`, "&#39;", "'", "&#xA;", "\n", "&#x9;", "\t")

func (w *xmlWriter) fields(v reflect.Value) {
	fields, unknown := xmlFields(v.Type())
	for _, f := range fields {
		x := v.Field(f.index)
		switch x.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Map:
			if x.IsNil() {
				continue
			}
		case reflect.String:
			if f.omit && x.Len() == 0 {
				continue
			}
		}
		w.value(f.name, x, f.item)
	}
	if unknown >= 0 {
		for _, raw := range v.Field(unknown).Interface().(Unknown) {
			w.line(raw)
		}
	}
}

func (w *xmlWriter) value(name string, v reflect.Value, item string) {
	if v.Type() == idType {
		w.leaf(name, v.Interface().(dto.ID).Dashed())
		return
	}
	switch v.Kind() {
	case reflect.String:
		w.leaf(name, v.String())
	case reflect.Bool, reflect.Int:
		w.leaf(name, fmt.Sprint(v.Interface()))
	case reflect.Pointer:
		w.value(name, v.Elem(), item)
	case reflect.Struct:
		w.group(name, false, func() { w.fields(v) })
	case reflect.Slice:
		w.group(name, v.Len() == 0, func() {
			for i := range v.Len() {
				w.value(itemName(item), v.Index(i), "")
			}
		})
	case reflect.Map:
		w.group(name, v.Len() == 0, func() {
			keys := v.MapKeys()
			slices.SortFunc(keys, func(a, b reflect.Value) int { return strings.Compare(a.String(), b.String()) })
			for _, k := range keys {
				w.group("item", false, func() {
					w.group("key", false, func() { w.leaf("string", k.String()) })
					elem := xmlRoot
					if v.Type().Elem() == idType {
						elem = "guid"
					}
					w.group("value", false, func() { w.value(elem, v.MapIndex(k), "") })
				})
			}
		})
	}
}

func marshalConfig[T any](c *T) []byte {
	w := &xmlWriter{depth: 1}
	w.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n<" + xmlRoot + ` xmlns:xsi="` + xsiSpace +
		`" xmlns:xsd="http://www.w3.org/2001/XMLSchema">`)
	w.fields(reflect.ValueOf(c).Elem())
	w.WriteString("\n</" + xmlRoot + ">")
	return w.Bytes()
}

func unmarshalConfig[T any](data []byte, c *T) error {
	n, err := parseXML(data)
	if err != nil {
		return err
	}
	if n.name != xmlRoot {
		return fmt.Errorf("unerwartetes Wurzelelement %q", n.name)
	}
	return decodeStruct(n, reflect.ValueOf(c).Elem())
}

// configFile hält eine Plugin-Konfiguration im Speicher. get liefert einen Stand, der sich nicht mehr ändert.
type configFile[T any] struct {
	path     string
	defaults func() *T
	mu       sync.RWMutex
	cur      *T
	exists   bool
	err      error // Datei vorhanden, aber nicht lesbar: dann wird sie auch nicht überschrieben
}

func openConfig[T any](path string, defaults func() *T) *configFile[T] {
	f := &configFile[T]{path: path, defaults: defaults}
	f.reload()
	return f
}

// reload liest die Datei neu ein (etwa nach einer Änderung von außen).
func (f *configFile[T]) reload() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cur, f.exists, f.err = f.defaults(), false, nil
	r, err := os.Open(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		defer r.Close()
		var data []byte
		if data, err = io.ReadAll(io.LimitReader(r, xmlMaxSize+1)); err == nil && len(data) > xmlMaxSize {
			err = errors.New("Datei zu groß")
		}
		if err == nil {
			c := f.defaults()
			if err = unmarshalConfig(data, c); err == nil {
				f.cur, f.exists = c, true
			}
		}
	}
	if err != nil {
		f.err = fmt.Errorf("%s: %w", f.path, err)
	}
	return f.err
}

func (f *configFile[T]) get() (c *T, exists bool, err error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.cur, f.exists, f.err
}

// update ändert eine Kopie, schreibt sie und macht sie erst dann gültig.
func (f *configFile[T]) update(change func(*T) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	c := f.defaults()
	if err := unmarshalConfig(marshalConfig(f.cur), c); err != nil {
		return err
	}
	if err := change(c); err != nil {
		return err
	}
	if err := writeFile(f.path, marshalConfig(c)); err != nil {
		return err
	}
	f.cur, f.exists = c, true
	return nil
}

// setJSON übernimmt, was die Einstellungsseite schickt. Was darin fehlt, bekommt wie im Original den Vorgabewert; Unbekanntes bleibt.
func (f *configFile[T]) setJSON(data []byte) error {
	return f.update(func(c *T) error {
		next := f.defaults()
		if err := dto.Decode(bytes.NewReader(data), next); err != nil {
			return fmt.Errorf("%w: %v", ErrBadRequest, err)
		}
		keepUnknown(reflect.ValueOf(c).Elem(), reflect.ValueOf(next).Elem())
		*c = *next
		return nil
	})
}

// keepUnknown übernimmt die unbekannten Elemente aus dem alten Stand; aus JSON kommen sie nie.
func keepUnknown(from, to reflect.Value) {
	fields, unknown := xmlFields(to.Type())
	if unknown >= 0 {
		to.Field(unknown).Set(from.Field(unknown))
	}
	for _, f := range fields {
		a, b := from.Field(f.index), to.Field(f.index)
		switch {
		case b.Kind() == reflect.Map && b.Type().Elem().Kind() == reflect.Struct:
			for _, k := range b.MapKeys() {
				old := a.MapIndex(k)
				if !old.IsValid() {
					old = reflect.Zero(b.Type().Elem())
				}
				e := reflect.New(b.Type().Elem()).Elem()
				e.Set(b.MapIndex(k))
				keepUnknown(old, e)
				b.SetMapIndex(k, e)
			}
		case b.Kind() == reflect.Slice && b.Type().Elem().Kind() == reflect.Struct:
			for i := range b.Len() {
				e, zero := b.Index(i), reflect.Zero(b.Type().Elem())
				keepUnknown(zero, e)
				if i < a.Len() {
					same := reflect.New(b.Type().Elem()).Elem()
					same.Set(a.Index(i))
					keepUnknown(zero, same)
					if reflect.DeepEqual(same.Interface(), e.Interface()) {
						e.Set(a.Index(i))
					}
				}
			}
		}
	}
}

// writeFile ersetzt die Datei in einem Schritt. Neue Dateien sind nur für den Dienst lesbar: Darin stehen Passwörter.
func writeFile(path string, data []byte) error {
	mode := fs.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	t, err := os.CreateTemp(filepath.Dir(path), ".neu-*")
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	_, err = t.Write(data)
	err = errors.Join(err, t.Chmod(mode), t.Sync(), t.Close())
	if err != nil {
		return err
	}
	return os.Rename(t.Name(), path)
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
