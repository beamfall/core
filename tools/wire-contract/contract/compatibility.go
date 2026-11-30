package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ValidateVersionTransition permits additive changes within a major version and
// requires a major bump for removals or changed existing shapes.
func ValidateVersionTransition(previousJSON []byte, current Snapshot) error {
	var previous map[string]any
	if err := json.Unmarshal(previousJSON, &previous); err != nil {
		return fmt.Errorf("decode previous wire contract: %w", err)
	}
	previousVersion, _ := previous["contractVersion"].(string)
	oldVersion, err := parseVersion(previousVersion)
	if err != nil {
		return fmt.Errorf("previous contract: %w", err)
	}
	newVersion, err := parseVersion(current.ContractVersion)
	if err != nil {
		return fmt.Errorf("new contract: %w", err)
	}
	if compareVersion(newVersion, oldVersion) <= 0 {
		return fmt.Errorf("contract version %s must be newer than %s", current.ContractVersion, previousVersion)
	}
	if newVersion[0] > oldVersion[0] {
		return nil
	}
	return validateAdditiveSnapshot(previous, current)
}

// ValidateAdditiveRefresh permits regenerating the current artifact only when
// its version and bytes are unchanged. Normal publication uses
// ValidateVersionTransition and requires a newer version for content changes.
func ValidateAdditiveRefresh(previousJSON []byte, current Snapshot) error {
	var previous map[string]any
	if err := json.Unmarshal(previousJSON, &previous); err != nil {
		return fmt.Errorf("decode previous wire contract: %w", err)
	}
	previousVersion, _ := previous["contractVersion"].(string)
	if previousVersion != current.ContractVersion {
		return fmt.Errorf(
			"additive refresh version %s does not match current artifact %s",
			current.ContractVersion,
			previousVersion,
		)
	}
	currentJSON, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return fmt.Errorf("encode current wire contract: %w", err)
	}
	currentJSON = append(currentJSON, '\n')
	if !bytes.Equal(previousJSON, currentJSON) {
		return errors.New("active wire contract changed without a version bump")
	}
	return nil
}

func validateAdditiveSnapshot(previous map[string]any, current Snapshot) error {
	currentJSON, err := json.Marshal(current)
	if err != nil {
		return err
	}
	var next map[string]any
	if err := json.Unmarshal(currentJSON, &next); err != nil {
		return err
	}
	delete(previous, "contractVersion")
	delete(next, "contractVersion")
	for _, metadata := range []string{"compatibility", "knownDrift"} {
		delete(previous, metadata)
		delete(next, metadata)
	}
	if !protocolLevelAdditive(previous, next) {
		return fmt.Errorf("wire contract lowers deviceSession.protocol; bump the major version")
	}
	if !jsonSubset(previous, next) {
		return fmt.Errorf("wire contract removes or changes an existing shape; bump the major version")
	}
	return nil
}

// protocolLevelAdditive is the one scalar that may change in an additive
// release (CORE-3619). deviceSession.protocol levels are cumulative, so a
// higher level only adds behaviour: when both snapshots carry a numeric level
// and the new one is not lower, the old value is written into previous so
// jsonSubset compares everything else as before. A lower level answers false;
// any other shape is left for jsonSubset to judge.
func protocolLevelAdditive(previous, next map[string]any) bool {
	oldSession, ok := previous["deviceSession"].(map[string]any)
	if !ok {
		return true
	}
	newSession, ok := next["deviceSession"].(map[string]any)
	if !ok {
		return true
	}
	oldLevel, oldOK := oldSession["protocol"].(float64)
	newLevel, newOK := newSession["protocol"].(float64)
	if !oldOK || !newOK {
		return true
	}
	if newLevel < oldLevel {
		return false
	}
	oldSession["protocol"] = newLevel
	return true
}

func parseVersion(raw string) ([3]int, error) {
	var version [3]int
	parts := strings.Split(strings.TrimPrefix(raw, "v"), ".")
	if len(parts) != 3 {
		return version, fmt.Errorf("version %q is not semantic x.y.z", raw)
	}
	for i, part := range parts {
		value, err := strconv.Atoi(part)
		if err != nil || value < 0 {
			return version, fmt.Errorf("version %q is not semantic x.y.z", raw)
		}
		version[i] = value
	}
	return version, nil
}

func compareVersion(a, b [3]int) int {
	for i := range a {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

func jsonSubset(previous, next any) bool {
	switch old := previous.(type) {
	case map[string]any:
		current, ok := next.(map[string]any)
		if !ok {
			return false
		}
		for key, value := range old {
			candidate, found := current[key]
			if !found || !jsonSubset(value, candidate) {
				return false
			}
		}
		return true
	case []any:
		current, ok := next.([]any)
		if !ok {
			return false
		}
		for i, value := range old {
			if isJSONScalar(value) {
				// A scalar list (an enum's values) is a set: inserting a value
				// in sorted order shifts the others but removes none.
				if !containsScalar(current, value) {
					return false
				}
				continue
			}
			key, keyed := jsonIdentity(value)
			if !keyed {
				if i >= len(current) || !jsonSubset(value, current[i]) {
					return false
				}
				continue
			}
			matched := false
			for _, candidate := range current {
				candidateKey, candidateKeyed := jsonIdentity(candidate)
				if candidateKeyed && candidateKey == key && jsonSubset(value, candidate) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		}
		return true
	default:
		return fmt.Sprint(previous) == fmt.Sprint(next)
	}
}

func isJSONScalar(value any) bool {
	switch value.(type) {
	case map[string]any, []any:
		return false
	}
	return true
}

func containsScalar(list []any, value any) bool {
	for _, candidate := range list {
		if isJSONScalar(candidate) && fmt.Sprint(candidate) == fmt.Sprint(value) {
			return true
		}
	}
	return false
}

func jsonIdentity(value any) (string, bool) {
	object, ok := value.(map[string]any)
	if !ok {
		return "", false
	}
	for _, field := range []string{"field", "name", "operationID", "pattern", "ticket"} {
		if identity, ok := object[field].(string); ok && identity != "" {
			return field + ":" + identity, true
		}
	}
	return "", false
}
