//go:build !beamfall_appstore && !beamfall_noagent

package auth

// AgentAPICompiled reports whether this binary carries the agent API: the
// diagnostics and agent token tiers and the agentCatalog and diagnosticsBundle
// fields. Builds tagged beamfall_noagent, and App Store builds
// (beamfall_appstore), compile it out (CORE-4044).
const AgentAPICompiled = true
