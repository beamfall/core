package config

import "testing"

// TestLoadAgentAccess (CORE-4044): agent access defaults to off, is set by
// BEAMFALL_AGENT_ACCESS or --agent-access (the flag wins), and rejects other
// values; profiles default off.
func TestLoadAgentAccess(t *testing.T) {
	env := func(values map[string]string) func(string) (string, bool) {
		return func(name string) (string, bool) { v, ok := values[name]; return v, ok }
	}
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, env(nil))
	if err != nil || cfg.AgentAccess != "off" || cfg.AgentAllowProfiles {
		t.Fatalf("defaults = %q/%v, %v; want off/false", cfg.AgentAccess, cfg.AgentAllowProfiles, err)
	}
	cfg, err = Load([]string{"--data-dir", t.TempDir()}, env(map[string]string{"BEAMFALL_AGENT_ACCESS": " Agent ", "BEAMFALL_AGENT_ALLOW_PROFILES": "true"}))
	if err != nil || cfg.AgentAccess != "agent" || !cfg.AgentAllowProfiles {
		t.Fatalf("env = %q/%v, %v; want agent/true", cfg.AgentAccess, cfg.AgentAllowProfiles, err)
	}
	cfg, err = Load([]string{"--data-dir", t.TempDir(), "--agent-access", "diagnostics", "--agent-allow-profiles"}, env(map[string]string{"BEAMFALL_AGENT_ACCESS": "agent"}))
	if err != nil || cfg.AgentAccess != "diagnostics" || !cfg.AgentAllowProfiles {
		t.Fatalf("flag = %q/%v, %v; want diagnostics/true", cfg.AgentAccess, cfg.AgentAllowProfiles, err)
	}
	if _, err := Load([]string{"--data-dir", t.TempDir()}, env(map[string]string{"BEAMFALL_AGENT_ACCESS": "all"})); err == nil {
		t.Fatal("Load accepted BEAMFALL_AGENT_ACCESS=all")
	}
	if _, err := Load([]string{"--data-dir", t.TempDir()}, env(map[string]string{"BEAMFALL_AGENT_ALLOW_PROFILES": "maybe"})); err == nil {
		t.Fatal("Load accepted BEAMFALL_AGENT_ALLOW_PROFILES=maybe")
	}
}
