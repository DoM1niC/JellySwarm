package dto

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
)

// Decode liest JSON so nachsichtig wie das Original: Zahlen und Wahrheitswerte dürfen als Text kommen,
// Aufzählungen auch als Zahl oder in anderer Schreibung, leere Texte zählen bei Zahlen/IDs als „nicht gesetzt“.
func Decode(r io.Reader, ziel any) error {
	roh, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	roh = bytes.TrimPrefix(roh, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(roh)) == 0 {
		return io.EOF
	}
	d := json.NewDecoder(bytes.NewReader(roh))
	d.UseNumber()
	var baum any
	if err := d.Decode(&baum); err != nil {
		return err
	}
	return assign(reflect.ValueOf(ziel).Elem(), baum, "")
}

var jsonUnmarshaler = reflect.TypeFor[json.Unmarshaler]()

func assign(v reflect.Value, x any, pfad string) error {
	if x == nil {
		v.SetZero()
		return nil
	}
	if v.Kind() == reflect.Pointer {
		if s, ok := x.(string); ok && s == "" && v.Type().Elem().Kind() != reflect.String {
			v.SetZero()
			return nil
		}
		n := reflect.New(v.Type().Elem())
		if err := assign(n.Elem(), x, pfad); err != nil {
			return err
		}
		v.Set(n)
		return nil
	}
	fehler := func() error { return fmt.Errorf("%s: %v passt nicht zu %s", pfad, x, v.Type()) }
	if v.Kind() != reflect.Slice && v.Kind() != reflect.Interface && reflect.PointerTo(v.Type()).Implements(jsonUnmarshaler) {
		b, _ := json.Marshal(x)
		if err := v.Addr().Interface().(json.Unmarshaler).UnmarshalJSON(b); err != nil {
			return fmt.Errorf("%s: %w", pfad, err)
		}
		return nil
	}
	switch v.Kind() {
	case reflect.String:
		s, ok := x.(string)
		if !ok {
			b, _ := json.Marshal(x)
			s = string(b)
		}
		if e, ok := v.Interface().(interface{ Values() []string }); ok {
			werte := e.Values()
			if n, ok := x.(json.Number); ok {
				if i, err := strconv.Atoi(n.String()); err == nil && i >= 0 && i < len(werte) {
					v.SetString(werte[i])
					return nil
				}
			}
			if s == "" {
				v.SetString("")
				return nil
			}
			for _, w := range werte {
				if strings.EqualFold(w, s) {
					v.SetString(w)
					return nil
				}
			}
			return fehler()
		}
		v.SetString(s)
	case reflect.Bool:
		switch b := x.(type) {
		case bool:
			v.SetBool(b)
		case string:
			w, err := strconv.ParseBool(strings.ToLower(b))
			if err != nil {
				return fehler()
			}
			v.SetBool(w)
		default:
			return fehler()
		}
	case reflect.Int, reflect.Int32, reflect.Int64:
		s := fmt.Sprint(x)
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			v.SetInt(n)
			return nil
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return fehler()
		}
		v.SetInt(int64(f))
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(fmt.Sprint(x), 64)
		if err != nil {
			return fehler()
		}
		v.SetFloat(f)
	case reflect.Slice:
		l, ok := x.([]any)
		if !ok {
			// manche Clients schicken Listen als „a,b,c“
			s, istText := x.(string)
			if !istText {
				return fehler()
			}
			if v.Type().Elem().Kind() == reflect.Uint8 {
				b, err := base64.StdEncoding.DecodeString(s)
				if err != nil {
					return fehler()
				}
				v.SetBytes(b)
				return nil
			}
			for _, t := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '|' }) {
				l = append(l, t)
			}
		}
		n := reflect.MakeSlice(v.Type(), len(l), len(l))
		for i := range l {
			if err := assign(n.Index(i), l[i], fmt.Sprintf("%s[%d]", pfad, i)); err != nil {
				return err
			}
		}
		v.Set(n)
	case reflect.Map:
		m, ok := x.(map[string]any)
		if !ok {
			return fehler()
		}
		n := reflect.MakeMapWithSize(v.Type(), len(m))
		for k, w := range m {
			e := reflect.New(v.Type().Elem()).Elem()
			if err := assign(e, w, pfad+"."+k); err != nil {
				return err
			}
			n.SetMapIndex(reflect.ValueOf(k), e)
		}
		v.Set(n)
	case reflect.Struct:
		m, ok := x.(map[string]any)
		if !ok {
			return fehler()
		}
		SetDefaults(v)
		f := FieldsOf(v.Type())
		for k, w := range m {
			i, ok := f[strings.ToLower(k)]
			if !ok {
				continue
			}
			if err := assign(v.Field(i), w, pfad+"."+k); err != nil {
				return err
			}
		}
	case reflect.Interface:
		v.Set(reflect.ValueOf(plain(x)))
	default:
		return fehler()
	}
	return nil
}

// plain ersetzt json.Number in frei geformten Werten.
func plain(x any) any {
	switch y := x.(type) {
	case json.Number:
		if i, err := y.Int64(); err == nil {
			return i
		}
		f, _ := y.Float64()
		return f
	case []any:
		for i := range y {
			y[i] = plain(y[i])
		}
	case map[string]any:
		for k := range y {
			y[k] = plain(y[k])
		}
	}
	return x
}
