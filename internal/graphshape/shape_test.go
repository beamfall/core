package graphshape

import (
	"slices"
	"testing"
	"time"
)

type EmbeddedShape struct {
	Title string `json:"title"`
}

type sampleShape struct {
	EmbeddedShape
	Blob    []byte            `json:"blob,omitempty"`
	Dynamic map[string]string `json:"dynamic"`
	Pointer *string           `json:"pointer"`
	When    time.Time         `json:"when"`
	Hidden  string            `json:"-"`
}

func TestShapeMatchesJSONSelectionShape(t *testing.T) {
	shape := Shape(sampleShape{})
	if shape.Kind != "object" {
		t.Fatalf("kind = %q, want object", shape.Kind)
	}
	children := shape.Children
	var names []string
	for _, child := range children {
		names = append(names, child.Name)
		if child.Name != "dynamic" && child.Kind != "scalar" {
			t.Fatalf("%s kind = %q, want scalar", child.Name, child.Kind)
		}
	}
	if !slices.Equal(names, []string{"blob", "dynamic", "pointer", "title", "when"}) {
		t.Fatalf("children = %v", names)
	}
	if !children[0].Optional {
		t.Fatal("blob optional = false, want true")
	}
	if !children[0].Nullable {
		t.Fatal("blob nullable = false, want true")
	}
	if !children[2].Nullable {
		t.Fatal("pointer nullable = false, want true")
	}
}

type recursiveShape struct {
	Children []recursiveShape `json:"children,omitempty"`
}

func TestShapeAddsMapAndRecursiveElementMetadata(t *testing.T) {
	shape := Shape(sampleShape{})
	dynamic := shape.Children[1]
	if dynamic.Kind != "map" || dynamic.Elem == nil || dynamic.Elem.Kind != "scalar" {
		t.Fatalf("candidate dynamic = %+v, want map with scalar element", dynamic)
	}

	recursive := Shape(recursiveShape{}).Children[0]
	if recursive.Kind != "list" || recursive.Elem == nil || recursive.Elem.Kind != "object" || !recursive.Elem.Recursive {
		t.Fatalf("candidate children = %+v, want recursive object element", recursive)
	}
}

func TestShapeRespectsNonNullListContract(t *testing.T) {
	type shape struct {
		Levels []string `json:"levels" graphshape:"nonnull"`
	}
	levels := Shape(shape{}).Children[0]
	if levels.Nullable || levels.Optional || levels.Kind != "list" || levels.Elem == nil || levels.Elem.Nullable {
		t.Fatalf("levels shape = %+v, want a required list of non-null elements", levels)
	}
}

type hiddenEmbed struct {
	Promoted string `json:"promoted"`
}

type Label string

type wireForm struct {
	hiddenEmbed
	Label
	Digest [2]byte `json:"digest"`
	Extra  *string `json:"extra,omitempty"`
}

type declaredShape struct {
	Promoted string `json:"promoted"`
}

func (declaredShape) WireShape() any { return wireForm{} }

// TestShapeFollowsEncodingJSONFieldRules pins the encoding/json rules the
// reflection mirrors: fields of an unexported embedded struct are promoted, an
// embedded non-struct keeps its Go name, a byte ARRAY is a list, and a
// WireShaper publishes its declared wire type.
func TestShapeFollowsEncodingJSONFieldRules(t *testing.T) {
	shape := Shape(declaredShape{})
	var names []string
	for _, child := range shape.Children {
		names = append(names, child.Name)
	}
	if want := []string{"Label", "digest", "extra", "promoted"}; !slices.Equal(names, want) {
		t.Fatalf("children = %v, want %v", names, want)
	}
	digest := shape.Children[1]
	if digest.Kind != "list" || digest.Elem == nil || digest.Elem.Kind != "scalar" {
		t.Fatalf("digest = %+v, want list of scalars", digest)
	}
	if extra := shape.Children[2]; !extra.Optional || !extra.Nullable {
		t.Fatalf("extra = %+v, want optional nullable", extra)
	}
}

type loopingShape struct{}

func (loopingShape) WireShape() any { return loopingShape{} }

func TestShapeRefusesSelfDeclaredWireShape(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Shape accepted a WireShape that returns another WireShaper")
		}
	}()
	Shape(loopingShape{})
}

type doublePtrLoopingShape struct{}

func (doublePtrLoopingShape) WireShape() any {
	var p *loopingShape
	return &p
}

func TestShapeRefusesPointerToWireShaper(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Shape accepted a WireShape that returns a double pointer to a WireShaper")
		}
	}()
	Shape(doublePtrLoopingShape{})
}

type customMarshaledStruct struct {
	Visible string `json:"visible"`
}

func (customMarshaledStruct) MarshalJSON() ([]byte, error) {
	return []byte(`{"visible":"x","extra":1}`), nil
}

type customShapedOnly struct {
	hidden string
}

func (customShapedOnly) WireShape() any {
	return struct {
		Visible string `json:"visible"`
	}{}
}

type customShapedWithMarshaler struct {
	hidden string
}

func (*customShapedWithMarshaler) WireShape() any {
	return struct {
		Visible string `json:"visible"`
		Extra   int    `json:"extra"`
	}{}
}

func (customShapedWithMarshaler) MarshalJSON() ([]byte, error) {
	return []byte(`{"visible":"x","extra":1}`), nil
}

type namedMapShaper map[string]string

func (namedMapShaper) WireShape() any {
	return struct {
		Key string `json:"key"`
	}{}
}

type recursiveWireNode struct {
	raw string
}

func (recursiveWireNode) WireShape() any {
	return struct {
		ID       string              `json:"id"`
		Children []recursiveWireNode `json:"children,omitempty"`
	}{}
}

type recursiveSlice []recursiveSlice
type recursiveMap map[string]recursiveMap

type cyclicEmbed struct {
	*cyclicEmbed
	Name string `json:"name"`
}

type shadowDeep struct {
	Level string `json:"level"`
	Deep  string `json:"deep"`
}

type shadowInner struct {
	shadowDeep
	Name  string `json:"name"`
	Inner string `json:"inner"`
	Level string `json:"level"`
	Untag string
}

type shadowOuter struct {
	shadowInner
	Name  *string `json:"name,omitempty"`
	Untag string  `json:"Untag"`
}

func TestShapeEdgeCases(t *testing.T) {
	if got := Shape(nil); got.Kind != "scalar" {
		t.Fatalf("Shape(nil) = %+v, want scalar", got)
	}

	// Open vs WireShaper: custom MarshalJSON without WireShaper sets Open;
	// WireShaper replaces the shape and preserves Open when the type also has
	// its own MarshalJSON, while a non-marshaling WireShaper keeps Open=false.
	if open := Shape(customMarshaledStruct{}); !open.Open {
		t.Fatal("customMarshaledStruct Open = false, want true")
	}
	shapedOnly := Shape(customShapedOnly{})
	if shapedOnly.Open || len(shapedOnly.Children) != 1 || shapedOnly.Children[0].Name != "visible" {
		t.Fatalf("customShapedOnly = %+v, want closed shape with visible", shapedOnly)
	}
	shaped := Shape(customShapedWithMarshaler{})
	if !shaped.Open || len(shaped.Children) != 2 || shaped.Children[0].Name != "extra" || shaped.Children[1].Name != "visible" {
		t.Fatalf("customShapedWithMarshaler = %+v, want Open shape with extra, visible", shaped)
	}
	nonStruct := Shape(namedMapShaper{})
	if nonStruct.Kind != "object" || len(nonStruct.Children) != 1 || nonStruct.Children[0].Name != "key" {
		t.Fatalf("namedMapShaper = %+v, want object{key}", nonStruct)
	}

	// Recursive WireShaper, slice, map, and embedded pointer cycle terminate cleanly.
	type nestedEntry struct {
		Name     string        `json:"name"`
		Children []nestedEntry `json:"children,omitempty"`
	}
	type nestedOuter struct {
		Entries []nestedEntry `json:"entries"`
	}
	nested := Shape(nestedOuter{})
	if len(nested.Children) != 1 || nested.Children[0].Name != "entries" {
		t.Fatalf("nestedOuter = %+v, want [entries]", nested)
	}
	entriesElem := nested.Children[0].Elem
	if entriesElem == nil || entriesElem.Kind != "object" || len(entriesElem.Children) != 2 || entriesElem.Children[0].Name != "children" {
		t.Fatalf("nestedOuter.entries.elem = %+v, want object{children, name}", entriesElem)
	}
	innerChildren := entriesElem.Children[0]
	if innerChildren.Kind != "list" || innerChildren.Recursive || innerChildren.Elem == nil || innerChildren.Elem.Kind != "object" || !innerChildren.Elem.Recursive {
		t.Fatalf("nestedEntry.children = %+v, want list of recursive object element", innerChildren)
	}

	recWire := Shape(recursiveWireNode{})
	if recWire.Kind != "object" || len(recWire.Children) != 2 || recWire.Children[0].Name != "children" || recWire.Children[0].Elem == nil || !recWire.Children[0].Elem.Recursive {
		t.Fatalf("recursiveWireNode = %+v, want recursive children element", recWire)
	}
	recSlice := Shape(recursiveSlice(nil))
	if recSlice.Kind != "list" || recSlice.Elem == nil || recSlice.Elem.Kind != "list" || !recSlice.Elem.Recursive {
		t.Fatalf("recursiveSlice = %+v, want list of recursive list", recSlice)
	}
	recMap := Shape(recursiveMap(nil))
	if recMap.Kind != "map" || recMap.Elem == nil || recMap.Elem.Kind != "map" || !recMap.Elem.Recursive {
		t.Fatalf("recursiveMap = %+v, want map of recursive map", recMap)
	}
	cyc := Shape(cyclicEmbed{})
	if len(cyc.Children) != 1 || cyc.Children[0].Name != "name" {
		t.Fatalf("cyclicEmbed = %+v, want [name]", cyc)
	}

	// Embedded struct dominance: shallower depth shadows deeper embedded fields
	// without emitting duplicates.
	shadow := Shape(shadowOuter{})
	var shadowNames []string
	for _, c := range shadow.Children {
		shadowNames = append(shadowNames, c.Name)
		if c.Name == "name" && (!c.Optional || !c.Nullable) {
			t.Fatalf("shadowed name = %+v, want outer optional nullable", c)
		}
	}
	if want := []string{"Untag", "deep", "inner", "level", "name"}; !slices.Equal(shadowNames, want) {
		t.Fatalf("shadowOuter children = %v, want %v", shadowNames, want)
	}

	// Pointer slices, maps with struct elements, nested maps, and any fields.
	type container struct {
		AnyField   any                       `json:"anyField"`
		PtrSlice   []*EmbeddedShape          `json:"ptrSlice"`
		ValSlice   []EmbeddedShape           `json:"valSlice"`
		StructMap  map[string]EmbeddedShape  `json:"structMap"`
		PtrMap     map[string]*EmbeddedShape `json:"ptrMap"`
		NestedList [][]string                `json:"nestedList"`
	}
	c := Shape(container{})
	byName := map[string]Field{}
	for _, child := range c.Children {
		byName[child.Name] = child
	}
	if f := byName["anyField"]; f.Kind != "scalar" || !f.Nullable {
		t.Fatalf("anyField = %+v, want nullable scalar", f)
	}
	if f := byName["ptrSlice"]; f.Kind != "list" || f.Elem == nil || !f.Elem.Nullable || len(f.Elem.Children) != 1 {
		t.Fatalf("ptrSlice = %+v, want list of nullable object", f)
	}
	if f := byName["valSlice"]; f.Kind != "list" || f.Elem == nil || f.Elem.Nullable || len(f.Elem.Children) != 1 {
		t.Fatalf("valSlice = %+v, want list of non-null object", f)
	}
	if f := byName["structMap"]; f.Kind != "map" || f.Elem == nil || f.Elem.Kind != "object" || f.Elem.Nullable || len(f.Elem.Children) != 1 {
		t.Fatalf("structMap = %+v, want map of non-null object", f)
	}
	if f := byName["ptrMap"]; f.Kind != "map" || f.Elem == nil || f.Elem.Kind != "object" || !f.Elem.Nullable {
		t.Fatalf("ptrMap = %+v, want map of nullable object", f)
	}
	if f := byName["nestedList"]; f.Kind != "list" || f.Elem == nil || f.Elem.Kind != "list" || !f.Elem.Nullable || f.Elem.Elem == nil || f.Elem.Elem.Nullable {
		t.Fatalf("nestedList = %+v, want list of nullable list of non-null scalar", f)
	}
}
