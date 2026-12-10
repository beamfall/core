//go:build beamfall_appstore || beamfall_noagent

package graph

// profileText is never reached on a build without the agent API: the
// diagnosticsBundle field is not registered (CORE-4044). It returns an empty
// profile so this build links no runtime/pprof code from this package.
func profileText(name string) DiagnosticsProfile {
	return DiagnosticsProfile{Name: name}
}
