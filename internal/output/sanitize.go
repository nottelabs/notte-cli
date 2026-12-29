package output

import (
	"reflect"
	"strconv"

	apierrors "github.com/nottelabs/notte-cli/internal/errors"
)

// StripControls removes from text the API sent everything a terminal would act
// on instead of display (see errors.StripTerminalControls). Newlines and tabs
// stay.
func StripControls(s string) string {
	return apierrors.StripTerminalControls(s)
}

// Sanitize returns a copy of v in which every string, at any depth (struct
// fields, pointers, slices, maps, interfaces), has been through StripControls,
// for printing data the API returned as text. Much of it comes from people the
// user does not control: a persona's emails and texts, page content, file
// names. A map key holding a control or format character is escaped instead
// (\x1b, \u202e), and escaped again while that collides with another key, so
// no entry is lost. v itself is not changed, and unexported fields keep their
// values. Byte slices are left as they are. JSON output never goes through
// this: its encoder escapes control characters.
func Sanitize[T any](v T) T {
	in := reflect.ValueOf(&v).Elem()
	if in.Kind() == reflect.Interface && in.IsNil() {
		return v
	}
	out := sanitizeValue(in)
	res := reflect.New(in.Type()).Elem()
	res.Set(out)
	return res.Interface().(T)
}

func sanitizeValue(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.String:
		return reflect.ValueOf(StripControls(v.String())).Convert(v.Type())
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(sanitizeValue(v.Elem()))
		return out
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(sanitizeValue(v.Elem()))
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := range v.NumField() {
			if field := out.Field(i); field.CanSet() {
				field.Set(sanitizeValue(v.Field(i)))
			}
		}
		return out
	case reflect.Slice:
		if v.IsNil() || v.Type().Elem().Kind() == reflect.Uint8 {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := range v.Len() {
			out.Index(i).Set(sanitizeValue(v.Index(i)))
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := range v.Len() {
			out.Index(i).Set(sanitizeValue(v.Index(i)))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			key := iter.Key()
			if key.Kind() == reflect.String {
				key = safeMapKey(v, out, key)
			} else {
				key = sanitizeValue(key)
			}
			out.SetMapIndex(key, sanitizeValue(iter.Value()))
		}
		return out
	}
	return v
}

// safeMapKey is key with its controls escaped. When that names another key of
// the map (one spelling the escape out), it is escaped once more, until it is
// free, so the two keep separate entries.
func safeMapKey(src, dst, key reflect.Value) reflect.Value {
	k := key.String()
	escaped := EscapeControls(k)
	if escaped == k {
		return key
	}
	for {
		candidate := reflect.ValueOf(escaped).Convert(key.Type())
		if !src.MapIndex(candidate).IsValid() && !dst.MapIndex(candidate).IsValid() {
			return candidate
		}
		escaped = quoteInner(escaped)
	}
}

// EscapeControls is k, or when k holds a terminal control or a Unicode format
// character, k written as a Go string literal's contents (\x1b, \r, \u009b,
// \u202e), so that every byte of it can still be read off the screen. Its
// result holds no control, so applying it again changes nothing: a key
// Sanitize already escaped prints as it is.
func EscapeControls(k string) string {
	if StripControls(k) != k {
		return quoteInner(k)
	}
	return k
}

func quoteInner(k string) string {
	q := strconv.Quote(k)
	return q[1 : len(q)-1]
}
