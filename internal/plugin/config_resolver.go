package plugin

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ConfigScope identifies the configuration layer being read or modified.
type ConfigScope string

const (
	ConfigScopeServer  ConfigScope = "server"
	ConfigScopeLibrary ConfigScope = "library"
	ConfigScopeProfile ConfigScope = "profile"
)

// ParseConfigScope validates and normalizes a config scope string. An empty
// string defaults to server scope for backward compatibility.
func ParseConfigScope(raw string) (ConfigScope, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ConfigScopeServer, nil
	}
	if !slices.Contains(ConfigScopes(), trimmed) {
		return "", fmt.Errorf("unknown plugin config scope %q", raw)
	}
	return ConfigScope(trimmed), nil
}

// ResolvedConfigField describes one config field after resolving precedence
// across default < server < library < profile layers for a target scope.
type ResolvedConfigField struct {
	Spec            ConfigFieldSpec
	EffectiveValue  string
	EffectiveSource string
	ScopeValue      string
	ScopeConfigured bool
	InheritedValue  string
	InheritedSource string
	Overridden      bool
}

// ResolveEffectiveConfig computes inherited, scoped, and effective values for
// every declared config field according to default < server < library < profile.
func ResolveEffectiveConfig(
	fields []ConfigFieldSpec,
	serverVals map[string]string,
	libraryVals map[string]string,
	profileVals map[string]string,
	targetScope ConfigScope,
) []ResolvedConfigField {
	resolved := make([]ResolvedConfigField, 0, len(fields))
	for _, spec := range fields {
		item := ResolvedConfigField{Spec: spec}
		var inhVal, inhSrc string
		if spec.Default != "" {
			inhVal = spec.Default
			inhSrc = "default"
		}
		srvVal, srvOK := serverVals[spec.Name]
		libVal, libOK := libraryVals[spec.Name]
		profVal, profOK := profileVals[spec.Name]

		switch targetScope {
		case ConfigScopeLibrary:
			if srvOK {
				inhVal = srvVal
				inhSrc = string(ConfigScopeServer)
			}
			item.InheritedValue = inhVal
			item.InheritedSource = inhSrc
			item.ScopeValue = libVal
			item.ScopeConfigured = libOK
			item.Overridden = libOK
			if libOK {
				item.EffectiveValue = libVal
				item.EffectiveSource = string(ConfigScopeLibrary)
			} else {
				item.EffectiveValue = inhVal
				item.EffectiveSource = inhSrc
			}
		case ConfigScopeProfile:
			if srvOK {
				inhVal = srvVal
				inhSrc = string(ConfigScopeServer)
			}
			if libOK {
				inhVal = libVal
				inhSrc = string(ConfigScopeLibrary)
			}
			item.InheritedValue = inhVal
			item.InheritedSource = inhSrc
			item.ScopeValue = profVal
			item.ScopeConfigured = profOK
			item.Overridden = profOK
			if profOK {
				item.EffectiveValue = profVal
				item.EffectiveSource = string(ConfigScopeProfile)
			} else {
				item.EffectiveValue = inhVal
				item.EffectiveSource = inhSrc
			}
		default:
			item.InheritedValue = inhVal
			item.InheritedSource = inhSrc
			item.ScopeValue = srvVal
			item.ScopeConfigured = srvOK
			item.Overridden = srvOK
			if srvOK {
				item.EffectiveValue = srvVal
				item.EffectiveSource = string(ConfigScopeServer)
			} else {
				item.EffectiveValue = inhVal
				item.EffectiveSource = inhSrc
			}
		}
		resolved = append(resolved, item)
	}
	return resolved
}

// ValidateScopedConfigPatch validates config writes and clears against declared
// field specs, scope permissions, value types, bounds, and patterns.
func ValidateScopedConfigPatch(
	fields []ConfigFieldSpec,
	scope ConfigScope,
	values map[string]any,
	clears []string,
) (map[string]string, []string, error) {
	parsedScope, err := ParseConfigScope(string(scope))
	if err != nil {
		return nil, nil, err
	}
	specs := make(map[string]ConfigFieldSpec, len(fields))
	for _, field := range fields {
		specs[field.Name] = field
	}
	writes := make(map[string]string, len(values))
	for name, raw := range values {
		spec, ok := specs[name]
		if !ok {
			return nil, nil, fmt.Errorf("unknown plugin config field")
		}
		if !ConfigFieldAllowsScope(spec, string(parsedScope)) {
			return nil, nil, fmt.Errorf("%s cannot be configured at %s scope", spec.Name, parsedScope)
		}
		encoded, err := normalizePluginConfigValue(spec, raw)
		if err != nil {
			return nil, nil, err
		}
		if err := ValidateConfigFieldValue(spec, encoded); err != nil {
			return nil, nil, err
		}
		writes[name] = encoded
	}
	validatedClears := make([]string, 0, len(clears))
	for _, name := range clears {
		spec, ok := specs[name]
		if !ok {
			return nil, nil, fmt.Errorf("unknown plugin config field")
		}
		if !ConfigFieldAllowsScope(spec, string(parsedScope)) {
			return nil, nil, fmt.Errorf("%s cannot be configured at %s scope", spec.Name, parsedScope)
		}
		if parsedScope == ConfigScopeServer && spec.Required && spec.Default == "" {
			return nil, nil, fmt.Errorf("required plugin config field cannot be cleared")
		}
		validatedClears = append(validatedClears, name)
	}
	return writes, validatedClears, nil
}

func normalizePluginConfigValue(spec ConfigFieldSpec, raw any) (string, error) {
	var value string
	switch spec.Type {
	case "flag":
		flag, ok := raw.(bool)
		if !ok {
			return "", fmt.Errorf("%s must be a boolean", spec.Name)
		}
		if flag {
			value = "1"
		} else {
			value = "0"
		}
	case "number":
		var number float64
		switch v := raw.(type) {
		case float64:
			number = v
		case float32:
			number = float64(v)
		case int:
			number = float64(v)
		case int64:
			number = float64(v)
		case json.Number:
			parsed, err := v.Float64()
			if err != nil {
				return "", fmt.Errorf("%s must be a number", spec.Name)
			}
			number = parsed
		default:
			return "", fmt.Errorf("%s must be a number", spec.Name)
		}
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return "", fmt.Errorf("%s must be a finite number", spec.Name)
		}
		value = strconv.FormatFloat(number, 'f', -1, 64)
	default:
		text, ok := raw.(string)
		if !ok {
			return "", fmt.Errorf("%s must be a string", spec.Name)
		}
		value = strings.TrimSpace(text)
	}
	if spec.Required && value == "" {
		return "", fmt.Errorf("%s is required", spec.Name)
	}
	if len(spec.Options) > 0 && value != "" {
		allowed := false
		for _, option := range spec.Options {
			if option.Value == value {
				allowed = true
				break
			}
		}
		if !allowed {
			return "", fmt.Errorf("%s must be one of the declared options", spec.Name)
		}
	}
	return value, nil
}

// ConfigChangeEvent describes a persisted plugin config write/clear event so
// runtime hosts (such as WASM runtimes or caches) can observe updates live.
type ConfigChangeEvent struct {
	PluginID    ID
	Scope       ConfigScope
	ScopeID     string
	UpdatedKeys []string
	ClearedKeys []string
	At          time.Time
}

// ConfigChangeBus broadcasts committed plugin configuration mutations to
// in-process runtime listeners without holding locks across callbacks.
type ConfigChangeBus struct {
	mu          sync.RWMutex
	nextID      uint64
	subscribers map[uint64]func(ConfigChangeEvent)
}

// NewConfigChangeBus constructs an empty live config change bus.
func NewConfigChangeBus() *ConfigChangeBus {
	return &ConfigChangeBus{
		subscribers: map[uint64]func(ConfigChangeEvent){},
	}
}

// Subscribe registers fn for config mutation events and returns an idempotent
// unsubscribe function.
func (b *ConfigChangeBus) Subscribe(fn func(ConfigChangeEvent)) func() {
	if b == nil || fn == nil {
		return func() {}
	}
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.subscribers[id] = fn
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.subscribers, id)
		b.mu.Unlock()
	}
}

// Publish delivers evt to a snapshot of active subscribers outside the bus lock.
func (b *ConfigChangeBus) Publish(evt ConfigChangeEvent) {
	if b == nil {
		return
	}
	b.mu.RLock()
	listeners := make([]func(ConfigChangeEvent), 0, len(b.subscribers))
	for _, fn := range b.subscribers {
		listeners = append(listeners, fn)
	}
	b.mu.RUnlock()
	for _, fn := range listeners {
		fn(evt)
	}
}
