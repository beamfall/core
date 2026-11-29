package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/beamfall/core/internal/capabilities"
	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/store"
)

func capabilitiesCommand(args []string, stdout io.Writer) error {
	if helpArg(args) {
		_, err := fmt.Fprint(stdout, capabilitiesHelp)
		return err
	}
	if len(args) > 1 || len(args) == 1 && args[0] != "--version" {
		return fmt.Errorf("%s", capabilitiesHelp)
	}
	if len(args) == 1 {
		return versionCommand(stdout)
	}
	// Reflect the *runtime* capability state: apply the operator's
	// persisted Workflow toggle overrides so a flipped capability is immediately
	// visible. When no readable catalog exists, report defaults.
	report := capabilities.CurrentWithOverrides(workflowOverrides())
	report.Version = ""
	report.Commit = ""
	report.BuildDate = ""
	report.BuildTags = nil
	report.CorrespondingSourceOfferURL = ""
	return writeCapabilitiesReport(stdout, report)
}

const capabilitiesHelp = `Usage: beamfall capabilities [--version]

Print runtime capabilities. With --version, print build metadata instead.
`

// workflowOverrides reads the operator's persisted Workflow capability toggles
// from the live catalog. A missing or unreadable catalog yields nil overrides.
func workflowOverrides() map[string]bool {
	cfg := config.Default()
	if value := os.Getenv("BEAMFALL_DATA_DIR"); value != "" {
		cfg.DataDir = value
	}
	if err := refuseInterruptedRestore(cfg.DataDir); err != nil {
		return nil
	}
	ctx := context.Background()
	st, err := store.OpenCatalogForInspection(ctx, cfg.DataDir)
	if err != nil {
		return nil
	}
	defer st.Close()
	overrides, err := st.CapabilityStates(ctx)
	if err != nil {
		return nil
	}
	return overrides
}

func versionCommand(stdout io.Writer) error {
	report := capabilities.Current()
	report.Capabilities = nil
	report.CapabilityStates = nil
	report.CapabilityManifest = nil
	return writeCapabilitiesReport(stdout, report)
}

func writeCapabilitiesReport(stdout io.Writer, report capabilities.Report) error {
	if err := report.Validate(); err != nil {
		return err
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}
