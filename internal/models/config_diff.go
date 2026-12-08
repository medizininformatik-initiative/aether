package models

import (
	"reflect"
	"strings"
)

// DiffConfigKeys returns the dotted YAML keys of the values in which a and b
// differ, in the order of the fields of ProjectConfig. It returns keys only,
// never values, because a configuration holds credentials.
func DiffConfigKeys(a, b ProjectConfig) []string {
	return diffStruct(reflect.ValueOf(a), reflect.ValueOf(b), "")
}

func diffStruct(a, b reflect.Value, prefix string) []string {
	var keys []string
	t := a.Type()
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("mapstructure"), ",")
		if name == "" || name == "-" {
			continue
		}
		key := prefix + name
		if field.Type.Kind() == reflect.Struct {
			keys = append(keys, diffStruct(a.Field(i), b.Field(i), key+".")...)
			continue
		}
		if !equalValues(a.Field(i), b.Field(i)) {
			keys = append(keys, key)
		}
	}
	return keys
}

// equalValues compares two values of one type like reflect.DeepEqual, but it
// treats a nil and an empty slice as equal at any depth. A state file
// cannot keep that difference: the JSON encoding of a nil slice differs from
// the encoding of an empty one, and an omitempty tag drops an empty slice.
func equalValues(a, b reflect.Value) bool {
	switch a.Kind() {
	case reflect.Slice:
		return equalSlices(a, b)
	case reflect.Pointer:
		return equalPointers(a, b)
	case reflect.Struct:
		return equalStructs(a, b)
	default:
		return reflect.DeepEqual(a.Interface(), b.Interface())
	}
}

func equalSlices(a, b reflect.Value) bool {
	if a.Len() != b.Len() {
		return false
	}
	for i := 0; i < a.Len(); i++ {
		if !equalValues(a.Index(i), b.Index(i)) {
			return false
		}
	}
	return true
}

func equalPointers(a, b reflect.Value) bool {
	if a.IsNil() || b.IsNil() {
		return a.IsNil() == b.IsNil()
	}
	return equalValues(a.Elem(), b.Elem())
}

func equalStructs(a, b reflect.Value) bool {
	for i := 0; i < a.NumField(); i++ {
		if a.Type().Field(i).IsExported() && !equalValues(a.Field(i), b.Field(i)) {
			return false
		}
	}
	return true
}
