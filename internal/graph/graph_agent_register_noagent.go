//go:build beamfall_appstore || beamfall_noagent

package graph

// registerAgentAPIFields registers nothing: this build has no agent API
// (CORE-4044), so agentCatalog and diagnosticsBundle are unknown top-level
// fields and their dispatch entries are dropped at init.
func registerAgentAPIFields() {}
