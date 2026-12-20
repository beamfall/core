//go:build darwin

package integrationhost

// localInferenceShimEnforceable is false on darwin, where the local inference
// child is confined by sandbox-exec rather than the landlock shim.
func localInferenceShimEnforceable() bool { return false }
