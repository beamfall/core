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
