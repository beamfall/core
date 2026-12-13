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
// place. The returned type must not itself be a WireShaper.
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
	if t == nil {
		return Field{Kind: "scalar"}
	}
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t == timeType {
		return Field{Kind: "scalar"}
	}
	if slices.Contains(stack, t) {
		return Field{Kind: recursiveKind(t), Recursive: true}
	}
	if wire, ok := wireShape(t); ok {
		field := shape(wire, append(stack, t))
		field.Open = field.Open || customJSON(t)
		return field
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		// encoding/json writes only byte SLICES as base64 strings; byte
		// arrays stay JSON arrays of numbers.
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			return Field{Kind: "scalar"}
		}
		nextStack := stack
		if t.Name() != "" {
			nextStack = append(stack, t)
		}
		elem := shape(t.Elem(), nextStack)
		elem.Nullable = nullableJSON(t.Elem())
		return Field{Kind: "list", Elem: &elem, Children: elem.Children}
	case reflect.Map:
		nextStack := stack
		if t.Name() != "" {
			nextStack = append(stack, t)
		}
		elem := shape(t.Elem(), nextStack)
		elem.Nullable = nullableJSON(t.Elem())
		return Field{Kind: "map", Elem: &elem}
	case reflect.Struct:
		return Field{Kind: "object", Children: structFields(t, append(stack, t)), Open: customJSON(t)}
	default:
		return Field{Kind: "scalar"}
	}
}

func recursiveKind(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Struct:
		return "object"
	case reflect.Slice, reflect.Array:
		return "list"
	case reflect.Map:
		return "map"
	default:
		return "scalar"
	}
}

func customJSON(t reflect.Type) bool {
	return t.Implements(marshalerType) || reflect.PointerTo(t).Implements(marshalerType)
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
	if wire == nil {
		panic("graphshape: " + t.String() + " WireShape must return a non-nil type that is not a WireShaper")
	}
	base := wire
	for base.Kind() == reflect.Ptr {
		base = base.Elem()
	}
	if base.Implements(shaperType) || reflect.PointerTo(base).Implements(shaperType) {
		panic("graphshape: " + t.String() + " WireShape must return a non-nil type that is not a WireShaper")
	}
	return wire, true
}

type structCandidate struct {
	field  Field
	depth  int
	tagged bool
}

func structFields(t reflect.Type, stack []reflect.Type) []Field {
	type queueEntry struct {
		typ   reflect.Type
		depth int
	}
	queue := []queueEntry{{typ: t, depth: 0}}
	visited := map[reflect.Type]bool{}
	byName := map[string][]structCandidate{}

	for len(queue) > 0 {
		entry := queue[0]
		queue = queue[1:]
		if visited[entry.typ] {
			continue
		}
		visited[entry.typ] = true

		for i := 0; i < entry.typ.NumField(); i++ {
			f := entry.typ.Field(i)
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
					if !slices.Contains(stack, ft) && !visited[ft] {
						queue = append(queue, queueEntry{typ: ft, depth: entry.depth + 1})
					}
					continue
				}
			}
			tagged := name != ""
			if name == "" {
				name = f.Name
			}
			node := shape(f.Type, stack)
			node.Name = name
			node.Optional = optional
			// A producer that initializes a nilable field on every response can
			// declare the stronger wire contract explicitly.
			node.Nullable = nullableJSON(f.Type) && f.Tag.Get("graphshape") != "nonnull"
			byName[name] = append(byName[name], structCandidate{
				field:  node,
				depth:  entry.depth,
				tagged: tagged,
			})
		}
	}

	var fields []Field
	for _, candidates := range byName {
		if winner, ok := dominantCandidate(candidates); ok {
			fields = append(fields, winner.field)
		}
	}
	slices.SortFunc(fields, func(a, b Field) int {
		return strings.Compare(a.Name, b.Name)
	})
	return fields
}

// dominantCandidate mirrors encoding/json's promoted-field dominance rules:
// shallowest embedding depth wins, tagged fields beat untagged fields at the
// same depth, and ambiguous ties at the shallowest depth are omitted.
func dominantCandidate(candidates []structCandidate) (structCandidate, bool) {
	if len(candidates) == 1 {
		return candidates[0], true
	}
	minDepth := candidates[0].depth
	for _, c := range candidates[1:] {
		if c.depth < minDepth {
			minDepth = c.depth
		}
	}
	var shallow []structCandidate
	anyTagged := false
	for _, c := range candidates {
		if c.depth == minDepth {
			shallow = append(shallow, c)
			if c.tagged {
				anyTagged = true
			}
		}
	}
	if anyTagged {
		var tagged []structCandidate
		for _, c := range shallow {
			if c.tagged {
				tagged = append(tagged, c)
			}
		}
		shallow = tagged
	}
	if len(shallow) != 1 {
		return structCandidate{}, false
	}
	return shallow[0], true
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
