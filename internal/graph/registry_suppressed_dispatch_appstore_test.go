//go:build beamfall_appstore

package graph

var suppressedDispatchFields = map[string]bool{
	"agentcatalog":                 true, // CORE-4044: no agent API in App Store builds
	"diagnosticsbundle":            true,
	"capabilitystates":             true,
	"setcapabilityenabled":         true,
	"qbittorrentingest":            true,
	"setqbittorrentingest":         true,
	"livesourceconfig":             true,
	"setlivesourceconfig":          true,
	"jellyfincompat":               true,
	"setjellyfincompat":            true,
	"setprofileintegrationsignin":  true,
	"jellyfincompatkeys":           true,
	"createjellyfincompatkey":      true,
	"revokejellyfincompatkey":      true,
	"pluginworker":                 true,
	"approvepluginpermission":      true,
	"setpluginoutboundorigin":      true,
	"setpluginlocaloutboundorigin": true,
	"setpluginupdatesource":        true,
	"runpluginlifecycleaction":     true,
	"pluginregistries":             true,
	"fetchpluginregistrykeys":      true,
	"plugincatalog":                true,
	"setpluginregistries":          true,
	"installpluginfromcatalog":     true,
	"sideloadplugin":               true,
	"removeinstalledplugin":        true,
	"rollbackplugin":               true,
	"applystagedplugins":           true,
	"plugindiagnostics":            true,
}
