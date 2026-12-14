package graph

import (
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/beamfall/core/internal/graphquery"
	"github.com/beamfall/core/internal/graphshape"
)

// CORE-2878: a request may name only the arguments, input-object fields and
// nested fields the server declares. The dispatcher used to drop anything
// else silently, so a request that asked for a narrower behaviour (a
// createJellyfinCompatKey "scopes" list) ran with the default one instead.
// fieldArgumentRegistry is the argument declaration and resultTypes the
// nested-field declaration; both are what agents and the committed nested
// schema already advertise.

// legacyNativeArguments are undeclared arguments that shipped native clients
// still bind. Each is accepted and ignored, exactly as before CORE-2878, so
// the request runs; any other undeclared argument on the field is refused.
// Remove an entry once its clients repin (CORE-4262).
var legacyNativeArguments = map[string]map[string]bool{
	// apple-ui Sources/BeamfallKit/BeamfallClient+PluginSurfaces.swift
	// (PluginSurfaceQuery) and android-ui kit BeamfallClient.kt
	// (pluginSurfaceQuery) bind cursor; core never pages plugin surfaces by it.
	"pluginsurfacequery": {"cursor": true},
}

// legacyNativeSelections are undeclared nested fields, keyed by selection
// path, that shipped native clients still select. Each is accepted and
// answers nothing, exactly as before CORE-2878. Remove an entry once its
// clients repin (CORE-4262).
var legacyNativeSelections = map[string]map[string]bool{
	// beamfall-apple Sources/BeamfallMobile/MobileExperienceMode.swift
	// (ExperienceManifestSupplement) selects filters { id }; a section filter
	// declares field, label and value.
	"navigationManifest.layouts.sections.filters": {"id": true},
}

// resultShapes reflects every resultTypes entry once.
var resultShapes = sync.OnceValue(func() map[string]graphshape.Field {
	shapes := make(map[string]graphshape.Field, len(resultTypes))
	for name, result := range resultTypes {
		shapes[name] = graphshape.Shape(result)
	}
	return shapes
})

// validateDeclaredOccurrence refuses an occurrence that binds an undeclared
// argument or input-object field, or selects an undeclared nested field.
func validateDeclaredOccurrence(occurrence graphquery.Occurrence, wireName string) error {
	if err := validateDeclaredArguments(occurrence.Canonical, wireName, occurrence.Arguments); err != nil {
		return err
	}
	shape, ok := resultShapes()[occurrence.Canonical]
	if !ok {
		return nil
	}
	return validateDeclaredSelections(wireName, shape, occurrence.Selections)
}

func validateDeclaredArguments(field, wireName string, arguments map[string]any) error {
	declared := fieldArgumentRegistry[field]
	for _, name := range slices.Sorted(maps.Keys(arguments)) {
		argument, ok := declaredArgument(declared, name)
		if !ok && legacyNativeArguments[field][name] {
			continue
		}
		if !ok {
			return clientError(fmt.Sprintf("undeclared argument %q on field %q", name, wireName))
		}
		if err := validateDeclaredInput(wireName, name, argument, arguments[name]); err != nil {
			return err
		}
	}
	return nil
}

// validateDeclaredInput walks a bound argument value against its declaration.
// It checks only names: a value of the wrong kind is left to the resolver's
// own validation, and an object declared without Fields stays free-form.
func validateDeclaredInput(wireName, path string, argument NestedArgument, value any) error {
	return validateDeclaredInputWithAncestors(wireName, path, argument, value, nil)
}

func validateDeclaredInputWithAncestors(wireName, path string, argument NestedArgument, value any, objectAncestors []NestedArgument) error {
	if argument.Recursive && argument.Kind == "object" && len(argument.Fields) == 0 {
		targetIndex := len(objectAncestors) - 1 - argument.RecursiveUp
		if targetIndex >= 0 && targetIndex < len(objectAncestors) {
			argument = objectAncestors[targetIndex]
		}
	}
	switch argument.Kind {
	case "object":
		object, ok := value.(map[string]any)
		if !ok || len(argument.Fields) == 0 {
			return nil
		}
		nextAncestors := append(slices.Clone(objectAncestors), argument)
		for _, name := range slices.Sorted(maps.Keys(object)) {
			field, ok := declaredArgument(argument.Fields, name)
			if !ok {
				return clientError(fmt.Sprintf("undeclared input field %q in argument %q on field %q", name, path, wireName))
			}
			if err := validateDeclaredInputWithAncestors(wireName, path+"."+name, field, object[name], nextAncestors); err != nil {
				return err
			}
		}
	case "list":
		items, ok := value.([]any)
		if !ok || argument.Elem == nil {
			return nil
		}
		for _, item := range items {
			if err := validateDeclaredInputWithAncestors(wireName, path, *argument.Elem, item, objectAncestors); err != nil {
				return err
			}
		}
	case "map":
		object, ok := value.(map[string]any)
		if !ok || argument.Elem == nil {
			return nil
		}
		for _, key := range slices.Sorted(maps.Keys(object)) {
			if err := validateDeclaredInputWithAncestors(wireName, path+"."+key, *argument.Elem, object[key], objectAncestors); err != nil {
				return err
			}
		}
	case "union":
		var first error
		for _, alternative := range argument.AnyOf {
			if !unionAlternativeMatches(alternative, value) {
				continue
			}
			err := validateDeclaredInputWithAncestors(wireName, path, alternative, value, objectAncestors)
			if err == nil {
				return nil
			}
			if first == nil {
				first = err
			}
		}
		return first
	}
	return nil
}

func unionAlternativeMatches(alternative NestedArgument, value any) bool {
	switch value.(type) {
	case map[string]any:
		return alternative.Kind == "object" || alternative.Kind == "map"
	case []any:
		return alternative.Kind == "list"
	default:
		return true
	}
}

func declaredArgument(declared []NestedArgument, name string) (NestedArgument, bool) {
	index := slices.IndexFunc(declared, func(argument NestedArgument) bool { return argument.Name == name })
	if index < 0 {
		return NestedArgument{}, false
	}
	return declared[index], true
}

// validateDeclaredSelections walks a selection set against the reflected
// result shape. Below a map, a scalar, a recursive node, an object with its
// own JSON marshaler or an object that reflects no fields, the shape does not
// enumerate the wire fields, so any selection is accepted there.
func validateDeclaredSelections(path string, shape graphshape.Field, selections []graphquery.Selection) error {
	for shape.Kind == "list" && shape.Elem != nil {
		shape = *shape.Elem
	}
	if shape.Kind != "object" || shape.Recursive || shape.Open || len(shape.Children) == 0 {
		return nil
	}
	for _, selection := range selections {
		if selection.Name == "__typename" {
			continue
		}
		index := slices.IndexFunc(shape.Children, func(child graphshape.Field) bool { return child.Name == selection.Name })
		if index < 0 && legacyNativeSelections[path][selection.Name] {
			continue
		}
		if index < 0 {
			return clientError(fmt.Sprintf("undeclared field %q selected on %q", selection.Name, path))
		}
		if err := validateDeclaredSelections(path+"."+selection.Name, shape.Children[index], selection.Children); err != nil {
			return err
		}
	}
	return nil
}
