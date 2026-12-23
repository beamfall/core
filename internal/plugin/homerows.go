package plugin

import (
	"fmt"
	"strings"

	sdk "github.com/beamfall/plugin-sdk"
)

// HomeRowCandidate is one host-resolved Home row catalog entry contributed by
// an active plugin bundle (ADR-0251 §3.4).
type HomeRowCandidate struct {
	Key       string      `json:"key"`
	PluginID  ID          `json:"pluginID"`
	RowID     string      `json:"rowID"`
	Suggested bool        `json:"suggested,omitempty"`
	Section   SectionSpec `json:"section"`
}

// HomeRowKey returns the stable ADR-0251 §3.3 Home row key ("plugin.<id>.<row-id>")
// for pluginID and rowID.
func HomeRowKey(pluginID ID, rowID string) string {
	return fmt.Sprintf("plugin.%s.%s", CanonicalID(pluginID), strings.TrimSpace(rowID))
}

// HomeRowCatalog builds the deterministic list of Home row candidates across
// bundles, producing stable "plugin.<id>.<row-id>" keys and enforcing ADR-0251
// §3.4 limits (at most sdk.MaxHomeRows per plugin and at most
// sdk.MaxSuggestedHomeRows Suggested rows per plugin).
func HomeRowCatalog(bundles []Bundle) ([]HomeRowCandidate, error) {
	if len(bundles) == 0 {
		return nil, nil
	}
	seenPlugins := make(map[ID]bool, len(bundles))
	var out []HomeRowCandidate
	for _, bundle := range bundles {
		pluginID := CanonicalID(bundle.ID)
		if !ValidID(string(pluginID)) {
			return nil, fmt.Errorf("home row catalog: invalid plugin ID %q", bundle.ID)
		}
		if seenPlugins[pluginID] {
			return nil, fmt.Errorf("home row catalog: duplicate plugin ID %q", pluginID)
		}
		seenPlugins[pluginID] = true

		if len(bundle.HomeRows) == 0 {
			continue
		}
		if len(bundle.HomeRows) > sdk.MaxHomeRows {
			return nil, fmt.Errorf("plugin %s: homeRows count %d exceeds max %d", pluginID, len(bundle.HomeRows), sdk.MaxHomeRows)
		}

		seenRows := make(map[string]bool, len(bundle.HomeRows))
		suggestedCount := 0
		for _, row := range bundle.HomeRows {
			rowID := strings.TrimSpace(row.ID)
			if !ValidID(rowID) {
				return nil, fmt.Errorf("plugin %s: invalid home row ID %q", pluginID, row.ID)
			}
			if seenRows[rowID] {
				return nil, fmt.Errorf("plugin %s: duplicate home row ID %q", pluginID, rowID)
			}
			seenRows[rowID] = true

			if row.Suggested {
				suggestedCount++
				if suggestedCount > sdk.MaxSuggestedHomeRows {
					return nil, fmt.Errorf("plugin %s: suggested homeRows count %d exceeds max %d", pluginID, suggestedCount, sdk.MaxSuggestedHomeRows)
				}
			}

			section := row.SectionSpec
			section.ID = rowID
			out = append(out, HomeRowCandidate{
				Key:       HomeRowKey(pluginID, rowID),
				PluginID:  pluginID,
				RowID:     rowID,
				Suggested: row.Suggested,
				Section:   section,
			})
		}
	}
	return out, nil
}
