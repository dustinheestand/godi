package fakesource

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
)

type visitKey struct {
	ptr uintptr
	typ reflect.Type
}

// canonicalSnapshot produces a deterministic string representation of v,
// dereferencing pointers and reading unexported struct fields so in-place
// mutations of a scope token are detected even across shared references.
func canonicalSnapshot(v reflect.Value) string {
	var b strings.Builder
	writeSnapshot(&b, v, make(map[visitKey]bool))
	return b.String()
}

func writeSnapshot(b *strings.Builder, v reflect.Value, seen map[visitKey]bool) {
	if !v.IsValid() {
		b.WriteString("<invalid>")
		return
	}
	switch v.Kind() {
	case reflect.Bool:
		fmt.Fprintf(b, "%t", v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		fmt.Fprintf(b, "%d", v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		fmt.Fprintf(b, "%d", v.Uint())
	case reflect.Float32, reflect.Float64:
		fmt.Fprintf(b, "%g", v.Float())
	case reflect.Complex64, reflect.Complex128:
		fmt.Fprintf(b, "%v", v.Complex())
	case reflect.String:
		fmt.Fprintf(b, "%q", v.String())
	case reflect.Interface:
		if v.IsNil() {
			b.WriteString("<nil>")
			return
		}
		writeSnapshot(b, v.Elem(), seen)
	case reflect.Pointer:
		if v.IsNil() {
			b.WriteString("<nil>")
			return
		}
		k := visitKey{ptr: v.Pointer(), typ: v.Type()}
		if seen[k] {
			fmt.Fprintf(b, "<cycle:%#x>", v.Pointer())
			return
		}
		seen[k] = true
		defer delete(seen, k)
		b.WriteByte('&')
		writeSnapshot(b, v.Elem(), seen)
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			b.WriteString("<nil>")
			return
		}
		b.WriteByte('[')
		for i := range v.Len() {
			if i > 0 {
				b.WriteString(", ")
			}
			writeSnapshot(b, v.Index(i), seen)
		}
		b.WriteByte(']')
	case reflect.Struct:
		b.WriteString(v.Type().String())
		b.WriteByte('{')
		first := true
		for sf, fv := range v.Fields() {
			if !first {
				b.WriteString(", ")
			}
			first = false
			b.WriteString(sf.Name)
			b.WriteByte(':')
			writeSnapshot(b, fv, seen)
		}
		b.WriteByte('}')
	case reflect.Map:
		if v.IsNil() {
			b.WriteString("<nil>")
			return
		}
		entries := make([]string, 0, v.Len())
		iter := v.MapRange()
		for iter.Next() {
			var kb, vb strings.Builder
			writeSnapshot(&kb, iter.Key(), seen)
			writeSnapshot(&vb, iter.Value(), seen)
			entries = append(entries, kb.String()+":"+vb.String())
		}
		slices.Sort(entries)
		b.WriteString("map[")
		b.WriteString(strings.Join(entries, ", "))
		b.WriteByte(']')
	default:
		if v.IsNil() {
			b.WriteString("<nil>")
		} else {
			fmt.Fprintf(b, "%s(%#x)", v.Type(), v.Pointer())
		}
	}
}
