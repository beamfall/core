package graphshape

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"
)

var (
	timeType      = reflect.TypeOf(time.Time{})
	marshalerType = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
	shaperType    = reflect.TypeOf((*WireShaper)(nil)).Elem()
)

// WireShaper is implemented by a type whose own JSON marshaler writes a shape
// its exported fields do not reveal. WireShape returns a value whose type has
// exactly the shape that marshaler writes, and Shape reflects that type in its
// place. The returned type must not itself be a WireShaper. A WireShaper that
// also marshals itself stays Open, so selection validation is unchanged.
type WireShaper interface {
	WireShape() any
}

// Field is one node in a JSON-shaped reflection tree.
type Field struct {
	Name      string  `json:"name,omitempty"`
	Kind      string  `json:"kind"`
	Optional  bool    `json:"optional,omitempty"`
	Nullable  bool    `json:"nullable,omitempty"`
	Recursive bool    `json:"recursive,omitempty"`
	Elem      *Field  `json:"elem,omitempty"`
	Children  []Field `json:"children,omitempty"`
	// Open marks an object whose type has its own JSON marshaler: its wire
	// form may carry fields the reflected Children do not list, so a
	// selection validator accepts any field below it. It is not part of the
	// committed schema.
	Open bool `json:"-"`
}

// Shape describes v's recursive JSON serialization shape.
func Shape(v any) Field {
	return shape(reflect.TypeOf(v), nil)
}

func shape(t reflect.Type, stack []reflect.Type) Field {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		// encoding/json writes only byte SLICES as base64 strings; byte
		// arrays stay JSON arrays of numbers.
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			return Field{Kind: "scalar"}
		}
		elem := shape(t.Elem(), stack)
		return Field{Kind: "list", Elem: &elem, Children: elem.Children}
	case reflect.Map:
		elem := shape(t.Elem(), stack)
		return Field{Kind: "map", Elem: &elem}
	case reflect.Struct:
		if t == timeType {
			return Field{Kind: "scalar"}
		}
		if slices.Contains(stack, t) {
			return Field{Kind: "object", Recursive: true}
		}
		if wire, ok := wireShape(t); ok {
			field := shape(wire, append(stack, t))
			field.Open = field.Open || customJSON(t)
			return field
		}
		return Field{Kind: "object", Children: structFields(t, append(stack, t)), Open: customJSON(t)}
	default:
		return Field{Kind: "scalar"}
	}
}

// wireShape returns the declared wire type of a WireShaper, refusing a declared
// type that is itself a WireShaper so the substitution cannot loop.
func wireShape(t reflect.Type) (reflect.Type, bool) {
	var shaper WireShaper
	switch {
	case t.Implements(shaperType):
		shaper, _ = reflect.Zero(t).Interface().(WireShaper)
	case reflect.PointerTo(t).Implements(shaperType):
		shaper, _ = reflect.New(t).Interface().(WireShaper)
	default:
		return nil, false
	}
	wire := reflect.TypeOf(shaper.WireShape())
	if wire == nil || wire.Implements(shaperType) || reflect.PointerTo(wire).Implements(shaperType) {
		panic("graphshape: " + t.String() + " WireShape must return a non-nil type that is not a WireShaper")
	}
	return wire, true
}

func customJSON(t reflect.Type) bool {
	return t.Implements(marshalerType) || reflect.PointerTo(t).Implements(marshalerType)
}

func structFields(t reflect.Type, stack []reflect.Type) []Field {
	var fields []Field
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" && !embeddedStruct(f) {
			continue
		}
		name, optional, omit := jsonField(f)
		if omit {
			continue
		}
		if f.Anonymous && name == "" {
			ft := f.Type
			for ft.Kind() == reflect.Ptr {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && ft != timeType {
				fields = append(fields, structFields(ft, stack)...)
				continue
			}
		}
		if name == "" {
			name = f.Name
		}
		node := shape(f.Type, stack)
		node.Name = name
		node.Optional = optional
		// A producer that initializes a nilable field on every response can
		// declare the stronger wire contract explicitly.
		node.Nullable = nullableJSON(f.Type) && f.Tag.Get("graphshape") != "nonnull"
		fields = append(fields, node)
	}
	slices.SortFunc(fields, func(a, b Field) int {
		return strings.Compare(a.Name, b.Name)
	})
	return fields
}

// embeddedStruct reports an embedded struct (or pointer to one), whose exported
// fields encoding/json promotes even when the embedded type is unexported.
func embeddedStruct(f reflect.StructField) bool {
	if !f.Anonymous {
		return false
	}
	t := f.Type
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	return t.Kind() == reflect.Struct
}

func nullableJSON(t reflect.Type) bool {
	for t.Kind() == reflect.Ptr {
		return true
	}
	switch t.Kind() {
	case reflect.Interface, reflect.Map, reflect.Slice:
		return true
	default:
		return false
	}
}

func jsonField(f reflect.StructField) (name string, optional bool, omit bool) {
	tag, ok := f.Tag.Lookup("json")
	if !ok {
		return "", false, false
	}
	if tag == "-" {
		return "", false, true
	}
	name = tag
	for i, part := range strings.Split(tag, ",") {
		if i == 0 {
			name = part
			continue
		}
		if part == "omitempty" {
			optional = true
		}
	}
	return name, optional, false
}
