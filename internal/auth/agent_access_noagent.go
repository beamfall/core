//go:build beamfall_appstore || beamfall_noagent

package auth

// AgentAPICompiled is false: this binary has no agent API. Diagnostics and
// agent tokens never authenticate and the agent fields are not registered
// (CORE-4044).
const AgentAPICompiled = false
