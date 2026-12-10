//go:build !beamfall_appstore

package graph

// registerLiveSourceConfigFields adds the live source configuration surface.
// Source entry exists only on the web Console and the direct-distribution
// macOS Manager (ADR-0244 D6), so an App Store build never registers it.
func registerLiveSourceConfigFields() {
	queryFields["livesourceconfig"] = true
	mutationFields["setlivesourceconfig"] = true
	adminFields["livesourceconfig"] = true
	adminFields["setlivesourceconfig"] = true
	resultTypes["livesourceconfig"] = LiveSourceConfigStatus{}
	resultTypes["setlivesourceconfig"] = LiveSourceConfigStatus{}
}
