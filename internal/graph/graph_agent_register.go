//go:build !beamfall_appstore && !beamfall_noagent

package graph

import "slices"

// registerAgentAPIFields adds the agent API reads (CORE-2096, CORE-2097). Both
// need an Admin Session or a diagnostics or agent token; a cli token may not run
// them (CORE-4044). agentCatalog shipped as a session-tier field in
// client-core-wire 3.x, so it keeps that declared tier and is gated at runtime
// (runtimeAdminFields) until the next major contract. A server whose agent access is off refuses them as
// unknown top-level fields at request time, and a beamfall_noagent or
// beamfall_appstore build never registers them.
func registerAgentAPIFields() {
	queryFields["agentcatalog"] = true
	queryFields["diagnosticsbundle"] = true
	runtimeAdminFields["agentcatalog"] = true
	adminFields["diagnosticsbundle"] = true
	resultTypes["agentcatalog"] = AgentCatalogInfo{}
	resultTypes["diagnosticsbundle"] = DiagnosticsBundleInfo{}
	fieldArguments["diagnosticsbundle"] = diagnosticsBundleArguments()
	fieldArgumentRegistry["agentcatalog"] = []NestedArgument{}
	fieldArgumentRegistry["diagnosticsbundle"] = fieldArguments["diagnosticsbundle"]
}

func diagnosticsBundleArguments() []NestedArgument {
	args := serverLogsArguments()
	profiles := NestedArgument{Name: "profiles", Kind: "list", Optional: true, Elem: &NestedArgument{Kind: "string", Enum: diagnosticsProfiles}}
	return slices.Insert(args, len(args)-1, profiles) // keep names sorted: profiles sorts before requestId
}
