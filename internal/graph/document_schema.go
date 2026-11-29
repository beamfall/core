package graph

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/beamfall/core/internal/graphquery"
	"github.com/beamfall/core/internal/graphshape"
	"github.com/vektah/gqlparser/v2/ast"
)

// The result registry is populated by build-specific initialization.
var selectionShapes = sync.OnceValue(func() map[string]NestedField {
	shapes := make(map[string]NestedField, len(resultTypes))
	for name, result := range resultTypes {
		shapes[name] = graphshape.Shape(result)
	}
	return shapes
})

// Validate names on the selected operation before authorization or dispatch
// (CORE-2878). In particular, silently ignoring a scope argument could mint
// the default grant when the caller intended a narrower one.
func validateRootSelection(field *ast.Field) (graphquery.SelectionValidator, error) {
	canonical := strings.ToLower(field.Name)
	handler, ok := fieldHandlerRegistry[canonical]
	if !ok || field.Name != handler.wireName {
		return nil, clientError("unknown top-level field(s): " + field.Name)
	}
	for _, argument := range field.Arguments {
		if !slices.ContainsFunc(fieldArgumentRegistry[canonical], func(declared NestedArgument) bool {
			return declared.Name == argument.Name
		}) {
			return nil, fmt.Errorf("field %q has no argument %q", field.Name, argument.Name)
		}
	}
	return childSelectionValidator(field.Name, selectionShapes()[canonical], field.SelectionSet), nil
}

func childSelectionValidator(parent string, shape NestedField, selections ast.SelectionSet) graphquery.SelectionValidator {
	if len(selections) == 0 {
		return nil
	}
	for shape.Kind == "list" {
		shape = *shape.Elem
	}
	children := shape.SelectionFields()
	return func(field *ast.Field) (graphquery.SelectionValidator, error) {
		if len(field.Arguments) > 0 {
			return nil, fmt.Errorf("field %q has no argument %q", field.Name, field.Arguments[0].Name)
		}
		if shape.Kind == "map" {
			// Map keys are data rather than schema names.
			return childSelectionValidator(field.Name, *shape.Elem, field.SelectionSet), nil
		}
		for _, child := range children {
			if child.Name == field.Name {
				return childSelectionValidator(field.Name, child, field.SelectionSet), nil
			}
		}
		return nil, fmt.Errorf("field %q has no selectable field %q", parent, field.Name)
	}
}

// Validate closed input shapes on the values dispatch will consume. This
// covers inline objects, variables and their defaults. Open maps keep their
// dynamic keys, while a declared element shape still constrains their values.
func validateInputFields(argument NestedArgument, value any, path string) error {
	switch value := value.(type) {
	case map[string]any:
		if len(argument.Fields) != 0 {
			for _, name := range slices.Sorted(maps.Keys(value)) {
				index := slices.IndexFunc(argument.Fields, func(field NestedArgument) bool { return field.Name == name })
				if index < 0 {
					return fmt.Errorf("input %q has no field %q", path, name)
				}
				if err := validateInputFields(argument.Fields[index], value[name], path+"."+name); err != nil {
					return err
				}
			}
		} else if argument.Kind == "map" && argument.Elem != nil {
			for _, name := range slices.Sorted(maps.Keys(value)) {
				if err := validateInputFields(*argument.Elem, value[name], path+"."+name); err != nil {
					return err
				}
			}
		} else if argument.Kind == "union" {
			for _, option := range argument.AnyOf {
				if option.Kind == "object" || option.Kind == "map" {
					return validateInputFields(option, value, path)
				}
			}
		}
	case []any:
		if argument.Kind == "list" && argument.Elem != nil {
			for i, item := range value {
				if err := validateInputFields(*argument.Elem, item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
