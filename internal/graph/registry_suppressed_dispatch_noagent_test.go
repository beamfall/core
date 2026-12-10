//go:build beamfall_noagent && !beamfall_appstore

package graph

// A beamfall_noagent build compiles out the agent API (CORE-4044).
var suppressedDispatchFields = map[string]bool{
	"agentcatalog":      true,
	"diagnosticsbundle": true,
}
