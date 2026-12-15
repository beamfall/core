// Package graphquery validates and selects GraphQL executable documents for
// the hand-written graph dispatcher.
package graphquery

import (
	"container/list"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

// Documented request-cost budgets, enforced by PrepareOperation before the
// caller authenticates, allocates audit state, or dispatches resolvers. A
// document over any budget is rejected with one stable client-caused error and
// produces no store or resolver side effect. Each maximum is an exact
// boundary: a document sitting precisely at the limit is accepted.
//
//   - maxSelectionDepth bounds selection nesting; fields, inline fragments,
//     and fragment spreads each add one level. Lexical selection-set nesting
//     is also checked against it before parsing (see checkNesting).
//   - maxDocumentSelections bounds the total selection nodes visited during
//     validation. Fragment bodies are counted once per spread, so this is
//     also the fragment-amplification bound.
//   - maxExpandedOccurrences bounds top-level field occurrences after alias,
//     repetition, and fragment expansion.
//   - maxReachableFragments bounds the distinct fragment definitions
//     reachable from the selected operation.
//
// maxValueDepth and maxDocumentTokens (see checkNesting) bound value nesting
// and document breadth before parsing.
const (
	maxSelectionDepth      = 64
	maxDocumentSelections  = 4096
	maxExpandedOccurrences = 64
	maxReachableFragments  = 64
)

// Occurrence is one included top-level field occurrence in document order.
// Input is an occurrence-owned resolver-variable map: request variables plus
// materialized operation defaults, overlaid by this field's arguments.
// Arguments holds only the arguments the field binds in the document, each
// under its argument name, with variable references resolved. Selections is
// the field's nested selection set with fragments flattened (CORE-2878).
type Occurrence struct {
	Name        string
	Canonical   string
	ResponseKey string
	Aliased     bool
	Included    bool
	Input       map[string]any
	Arguments   map[string]any
	Selections  []Selection
}

// Selection is one nested field a top-level occurrence selects, by field name
// (never alias), with inline fragments and fragment spreads flattened into
// their parent and @include/@skip ignored: a field the document names is
// validated even when a directive excludes it.
type Selection struct {
	Name     string
	Children []Selection
}

// Operation is the selected, validated executable operation.
type Operation struct {
	Kind        ast.Operation
	Occurrences []Occurrence
}

// parseQuery is the parser entry point, replaceable by tests that prove a
// document is rejected before parsing.
var parseQuery = parser.ParseQuery

const (
	parseCacheCap       = 256
	maxCachedQueryBytes = 64 << 10
)

type parsedDocument struct {
	query      string
	doc        *ast.QueryDocument
	operations map[string]*ast.OperationDefinition
	fragments  map[string]*ast.FragmentDefinition
}

type documentCache struct {
	mu      sync.Mutex
	cap     int
	maxSize int
	entries map[string]*list.Element
	lru     list.List
}

var (
	defaultParseQueryPtr = reflect.ValueOf(parser.ParseQuery).Pointer()
	defaultDocumentCache = newDocumentCache(parseCacheCap, maxCachedQueryBytes)
)

func newDocumentCache(cap, maxSize int) *documentCache {
	return &documentCache{cap: cap, maxSize: maxSize}
}

func parseDocumentUncached(query string, parse func(*ast.Source) (*ast.QueryDocument, error)) (parsedDocument, error) {
	if err := checkNesting(query); err != nil {
		return parsedDocument{}, err
	}
	doc, err := parse(&ast.Source{Input: query})
	if err != nil {
		return parsedDocument{}, fmt.Errorf("invalid GraphQL document")
	}
	operations, fragments, err := definitions(doc)
	if err != nil {
		return parsedDocument{}, err
	}
	return parsedDocument{
		query:      query,
		doc:        doc,
		operations: operations,
		fragments:  fragments,
	}, nil
}

func (c *documentCache) getOrParse(query string, parse func(*ast.Source) (*ast.QueryDocument, error)) (parsedDocument, error) {
	if len(query) > c.maxSize {
		return parseDocumentUncached(query, parse)
	}
	c.mu.Lock()
	if el, ok := c.entries[query]; ok {
		c.lru.MoveToFront(el)
		entry := *el.Value.(*parsedDocument)
		c.mu.Unlock()
		return entry, nil
	}
	c.mu.Unlock()

	parsed, err := parseDocumentUncached(query, parse)
	if err != nil {
		return parsedDocument{}, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[query]; ok {
		c.lru.MoveToFront(el)
		return *el.Value.(*parsedDocument), nil
	}
	if c.entries == nil {
		c.entries = make(map[string]*list.Element)
	}
	entry := parsed
	c.entries[query] = c.lru.PushFront(&entry)
	if c.lru.Len() > c.cap {
		oldest := c.lru.Back()
		c.lru.Remove(oldest)
		delete(c.entries, oldest.Value.(*parsedDocument).query)
	}
	return parsed, nil
}

func parseDocument(query string) (parsedDocument, error) {
	if reflect.ValueOf(parseQuery).Pointer() != defaultParseQueryPtr {
		return parseDocumentUncached(query, parseQuery)
	}
	return defaultDocumentCache.getOrParse(query, parseQuery)
}

// PrepareOperation parses, validates, expands, and evaluates one operation.
// Schema-specific field membership/effect validation remains in package graph.
// Nesting budgets are checked lexically first, so the parser never recurses
// past them.
func PrepareOperation(query, operationName string, variables map[string]any) (Operation, error) {
	parsed, err := parseDocument(query)
	if err != nil {
		return Operation{}, err
	}
	operation, err := selectOperation(parsed.doc, parsed.operations, operationName)
	if err != nil {
		return Operation{}, err
	}
	if operation.Operation != ast.Query && operation.Operation != ast.Mutation {
		return Operation{}, fmt.Errorf("unsupported operation kind %q", operation.Operation)
	}
	if len(operation.Directives) != 0 {
		return Operation{}, fmt.Errorf("directives are not supported on operations")
	}
	base, declared, err := materializeVariables(operation, variables)
	if err != nil {
		return Operation{}, err
	}
	state := validationState{fragments: parsed.fragments, declaredVariables: declared, reachedFragments: map[string]bool{}}
	if err := state.validateSelections(operation.SelectionSet, 1, map[string]bool{}); err != nil {
		return Operation{}, err
	}
	root := "Query"
	if operation.Operation == ast.Mutation {
		root = "Mutation"
	}
	collector := occurrenceCollector{fragments: parsed.fragments, variables: base, rootType: root}
	if err := collector.collect(operation.SelectionSet, true, map[string]bool{}); err != nil {
		return Operation{}, err
	}
	return Operation{Kind: operation.Operation, Occurrences: collector.occurrences}, nil
}

func definitions(doc *ast.QueryDocument) (map[string]*ast.OperationDefinition, map[string]*ast.FragmentDefinition, error) {
	operations := make(map[string]*ast.OperationDefinition, len(doc.Operations))
	for _, operation := range doc.Operations {
		if operation.Name == "" {
			continue
		}
		if operations[operation.Name] != nil {
			return nil, nil, fmt.Errorf("duplicate operation name %q", operation.Name)
		}
		operations[operation.Name] = operation
	}
	fragments := make(map[string]*ast.FragmentDefinition, len(doc.Fragments))
	for _, fragment := range doc.Fragments {
		if fragments[fragment.Name] != nil {
			return nil, nil, fmt.Errorf("duplicate fragment name %q", fragment.Name)
		}
		fragments[fragment.Name] = fragment
	}
	return operations, fragments, nil
}

func selectOperation(doc *ast.QueryDocument, operations map[string]*ast.OperationDefinition, operationName string) (*ast.OperationDefinition, error) {
	if len(doc.Operations) == 0 {
		return nil, fmt.Errorf("document must contain an operation")
	}
	if len(doc.Operations) > 1 {
		for _, operation := range doc.Operations {
			if operation.Name == "" {
				return nil, fmt.Errorf("anonymous operation must be the only operation")
			}
		}
	}
	if operationName != "" {
		if operation := operations[operationName]; operation != nil {
			return operation, nil
		}
		return nil, fmt.Errorf("unknown operationName %q", operationName)
	}
	if len(doc.Operations) > 1 {
		return nil, fmt.Errorf("operationName is required for multiple operations")
	}
	return doc.Operations[0], nil
}

func materializeVariables(operation *ast.OperationDefinition, provided map[string]any) (map[string]any, map[string]bool, error) {
	values := cloneMap(provided)
	declared := make(map[string]bool, len(operation.VariableDefinitions))
	for _, definition := range operation.VariableDefinitions {
		if declared[definition.Variable] {
			return nil, nil, fmt.Errorf("duplicate variable definition %q", definition.Variable)
		}
		declared[definition.Variable] = true
		if _, exists := values[definition.Variable]; exists || definition.DefaultValue == nil {
			continue
		}
		value, err := decodeValue(definition.DefaultValue, values)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid default for variable %q", definition.Variable)
		}
		values[definition.Variable] = value
	}
	return values, declared, nil
}

type validationState struct {
	fragments         map[string]*ast.FragmentDefinition
	declaredVariables map[string]bool
	selections        int
	reachedFragments  map[string]bool
}

func (s *validationState) validateSelections(selections ast.SelectionSet, depth int, visiting map[string]bool) error {
	if len(selections) == 0 {
		return nil
	}
	if depth > maxSelectionDepth {
		return fmt.Errorf("GraphQL selection depth exceeds %d", maxSelectionDepth)
	}
	for _, selection := range selections {
		s.selections++
		if s.selections > maxDocumentSelections {
			return fmt.Errorf("GraphQL selection work exceeds %d", maxDocumentSelections)
		}
		switch selection := selection.(type) {
		case *ast.Field:
			if err := validateArguments(selection.Arguments, s.declaredVariables); err != nil {
				return fmt.Errorf("field %q: %w", selection.Name, err)
			}
			if _, err := includeSelection(selection.Directives, nil, s.declaredVariables, false); err != nil {
				return fmt.Errorf("field %q: %w", selection.Name, err)
			}
			if err := s.validateSelections(selection.SelectionSet, depth+1, visiting); err != nil {
				return err
			}
		case *ast.InlineFragment:
			if _, err := includeSelection(selection.Directives, nil, s.declaredVariables, false); err != nil {
				return err
			}
			if err := s.validateSelections(selection.SelectionSet, depth+1, visiting); err != nil {
				return err
			}
		case *ast.FragmentSpread:
			if _, err := includeSelection(selection.Directives, nil, s.declaredVariables, false); err != nil {
				return err
			}
			fragment := s.fragments[selection.Name]
			if fragment == nil {
				return fmt.Errorf("undefined fragment %q", selection.Name)
			}
			if len(fragment.Directives) != 0 {
				return fmt.Errorf("directives are not supported on fragment definitions")
			}
			if !s.reachedFragments[selection.Name] {
				s.reachedFragments[selection.Name] = true
				if len(s.reachedFragments) > maxReachableFragments {
					return fmt.Errorf("GraphQL reachable fragments exceed %d", maxReachableFragments)
				}
			}
			if visiting[selection.Name] {
				return fmt.Errorf("fragment cycle involving %q", selection.Name)
			}
			next := cloneBoolMap(visiting)
			next[selection.Name] = true
			if err := s.validateSelections(fragment.SelectionSet, depth+1, next); err != nil {
				return err
			}
		}
	}
	return nil
}

type occurrenceCollector struct {
	fragments   map[string]*ast.FragmentDefinition
	variables   map[string]any
	rootType    string
	occurrences []Occurrence
}

func (c *occurrenceCollector) collect(selections ast.SelectionSet, parentIncluded bool, visiting map[string]bool) error {
	for _, selection := range selections {
		switch selection := selection.(type) {
		case *ast.Field:
			included, err := includeSelection(selection.Directives, c.variables, nil, true)
			if err != nil {
				return fmt.Errorf("field %q: %w", selection.Name, err)
			}
			input := cloneMap(c.variables)
			arguments := make(map[string]any, len(selection.Arguments))
			for _, argument := range selection.Arguments {
				value, err := decodeValue(argument.Value, c.variables)
				if err != nil {
					return fmt.Errorf("field %q argument %q is invalid", selection.Name, argument.Name)
				}
				input[argument.Name] = value
				arguments[argument.Name] = value
			}
			responseKey := selection.Name
			aliased := selection.Alias != "" && selection.Alias != selection.Name
			if aliased {
				responseKey = selection.Alias
			}
			c.occurrences = append(c.occurrences, Occurrence{
				Name:        selection.Name,
				Canonical:   strings.ToLower(selection.Name),
				ResponseKey: responseKey,
				Aliased:     aliased,
				Included:    parentIncluded && included,
				Input:       input,
				Arguments:   arguments,
				Selections:  c.nestedSelections(selection.SelectionSet, nil),
			})
			if len(c.occurrences) > maxExpandedOccurrences {
				return fmt.Errorf("GraphQL expanded field work exceeds %d", maxExpandedOccurrences)
			}
		case *ast.InlineFragment:
			included, err := includeSelection(selection.Directives, c.variables, nil, true)
			if err != nil {
				return err
			}
			if selection.TypeCondition != "" && selection.TypeCondition != c.rootType {
				return fmt.Errorf("fragment type condition %q does not match %s", selection.TypeCondition, c.rootType)
			}
			if err := c.collect(selection.SelectionSet, parentIncluded && included, visiting); err != nil {
				return err
			}
		case *ast.FragmentSpread:
			included, err := includeSelection(selection.Directives, c.variables, nil, true)
			if err != nil {
				return err
			}
			fragment := c.fragments[selection.Name]
			if fragment.TypeCondition != c.rootType {
				return fmt.Errorf("fragment %q type condition %q does not match %s", selection.Name, fragment.TypeCondition, c.rootType)
			}
			if visiting[selection.Name] {
				return fmt.Errorf("fragment cycle involving %q", selection.Name)
			}
			next := cloneBoolMap(visiting)
			next[selection.Name] = true
			if err := c.collect(fragment.SelectionSet, parentIncluded && included, next); err != nil {
				return err
			}
		}
	}
	return nil
}

// nestedSelections flattens a nested selection set. validateSelections has
// already bounded its depth and rejected fragment cycles; visiting only keeps
// this walk finite on its own.
func (c *occurrenceCollector) nestedSelections(selections ast.SelectionSet, visiting map[string]bool) []Selection {
	var out []Selection
	for _, selection := range selections {
		switch selection := selection.(type) {
		case *ast.Field:
			out = append(out, Selection{Name: selection.Name, Children: c.nestedSelections(selection.SelectionSet, visiting)})
		case *ast.InlineFragment:
			out = append(out, c.nestedSelections(selection.SelectionSet, visiting)...)
		case *ast.FragmentSpread:
			fragment := c.fragments[selection.Name]
			if fragment == nil || visiting[selection.Name] {
				continue
			}
			next := cloneBoolMap(visiting)
			next[selection.Name] = true
			out = append(out, c.nestedSelections(fragment.SelectionSet, next)...)
		}
	}
	return out
}

func validateArguments(arguments ast.ArgumentList, declared map[string]bool) error {
	seen := map[string]bool{}
	for _, argument := range arguments {
		if seen[argument.Name] {
			return fmt.Errorf("duplicate argument %q", argument.Name)
		}
		seen[argument.Name] = true
		if err := validateValueVariables(argument.Value, declared); err != nil {
			return err
		}
	}
	return nil
}

func validateValueVariables(value *ast.Value, declared map[string]bool) error {
	if value == nil {
		return nil
	}
	if value.Kind == ast.Variable && !declared[value.Raw] {
		return fmt.Errorf("undefined variable %q", value.Raw)
	}
	for _, child := range value.Children {
		if err := validateValueVariables(child.Value, declared); err != nil {
			return err
		}
	}
	return nil
}

func includeSelection(directives ast.DirectiveList, variables map[string]any, declared map[string]bool, evaluate bool) (bool, error) {
	included := true
	seen := map[string]bool{}
	for _, directive := range directives {
		if directive.Name != "skip" && directive.Name != "include" {
			return false, fmt.Errorf("unsupported directive @%s", directive.Name)
		}
		if seen[directive.Name] {
			return false, fmt.Errorf("duplicate directive @%s", directive.Name)
		}
		seen[directive.Name] = true
		if len(directive.Arguments) != 1 || directive.Arguments[0].Name != "if" {
			return false, fmt.Errorf("directive @%s requires exactly one if argument", directive.Name)
		}
		if declared != nil {
			if err := validateValueVariables(directive.Arguments[0].Value, declared); err != nil {
				return false, err
			}
		}
		if !evaluate {
			continue
		}
		value, err := decodeValue(directive.Arguments[0].Value, variables)
		if err != nil {
			return false, fmt.Errorf("directive @%s has invalid if argument", directive.Name)
		}
		condition, ok := value.(bool)
		if !ok {
			return false, fmt.Errorf("directive @%s if argument must be a boolean", directive.Name)
		}
		if directive.Name == "skip" && condition || directive.Name == "include" && !condition {
			included = false
		}
	}
	return included, nil
}

func decodeValue(value *ast.Value, variables map[string]any) (any, error) {
	decoded, err := value.Value(variables)
	if err != nil {
		return nil, err
	}
	return normalizeJSONNumber(decoded), nil
}

func normalizeJSONNumber(value any) any {
	switch value := value.(type) {
	case int64:
		return float64(value)
	case []any:
		out := make([]any, len(value))
		for i := range value {
			out[i] = normalizeJSONNumber(value[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			out[key] = normalizeJSONNumber(item)
		}
		return out
	default:
		return value
	}
}

func cloneMap(values map[string]any) map[string]any {
	out := make(map[string]any, len(values))
	for key, value := range values {
		out[key] = cloneValue(value)
	}
	return out
}

func cloneValue(value any) any {
	switch value := value.(type) {
	case []any:
		out := make([]any, len(value))
		for i := range value {
			out[i] = cloneValue(value[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			out[key] = cloneValue(item)
		}
		return out
	default:
		return value
	}
}

func cloneBoolMap(values map[string]bool) map[string]bool {
	out := make(map[string]bool, len(values)+1)
	for key, value := range values {
		out[key] = value
	}
	return out
}

// EquivalentInputs reports structural equality for field-merging validation.
func EquivalentInputs(a, b map[string]any) bool { return reflect.DeepEqual(a, b) }

// SelectedOperationFields retains the compatibility helper used by focused
// tests; production callers use PrepareOperation and preserve occurrences.
func SelectedOperationFields(query, operationName string) (map[string]bool, error) {
	operation, err := PrepareOperation(query, operationName, nil)
	if err != nil {
		return nil, err
	}
	fields := map[string]bool{}
	for _, occurrence := range operation.Occurrences {
		fields[occurrence.Canonical] = true
	}
	return fields, nil
}

// TopLevelFields preserves the small helper used by focused tests.
func TopLevelFields(query string) map[string]bool {
	parsed, err := parseDocument(query)
	if err != nil {
		return map[string]bool{}
	}
	operation, err := selectOperation(parsed.doc, parsed.operations, "")
	if err != nil {
		return map[string]bool{}
	}
	fields := map[string]bool{}
	collectSyntacticFields(operation.SelectionSet, parsed.fragments, fields, map[string]bool{})
	return fields
}

func collectSyntacticFields(selections ast.SelectionSet, fragments map[string]*ast.FragmentDefinition, fields map[string]bool, visiting map[string]bool) {
	for _, selection := range selections {
		switch selection := selection.(type) {
		case *ast.Field:
			fields[strings.ToLower(selection.Name)] = true
		case *ast.InlineFragment:
			collectSyntacticFields(selection.SelectionSet, fragments, fields, visiting)
		case *ast.FragmentSpread:
			if visiting[selection.Name] || fragments[selection.Name] == nil {
				continue
			}
			next := cloneBoolMap(visiting)
			next[selection.Name] = true
			collectSyntacticFields(fragments[selection.Name].SelectionSet, fragments, fields, next)
		}
	}
}
