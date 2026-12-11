package config

import "testing"

// TestLoadPushProxyURL (CORE-4226): the proxy origin defaults to empty (the
// official proxy), is set by BEAMFALL_PUSH_PROXY_URL or --push-proxy-url, and
// must be an https origin or a loopback http one.
func TestLoadPushProxyURL(t *testing.T) {
	env := func(values map[string]string) func(string) (string, bool) {
		return func(name string) (string, bool) { v, ok := values[name]; return v, ok }
	}
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, env(nil))
	if err != nil || cfg.PushProxyURL != "" || cfg.PushRegistrationEnabled {
		t.Fatalf("defaults = %q/%v, %v; want empty/false", cfg.PushProxyURL, cfg.PushRegistrationEnabled, err)
	}
	cfg, err = Load([]string{"--data-dir", t.TempDir()}, env(map[string]string{"BEAMFALL_PUSH_PROXY_URL": " https://push.example.test "}))
	if err != nil || cfg.PushProxyURL != "https://push.example.test" {
		t.Fatalf("env = %q, %v", cfg.PushProxyURL, err)
	}
	cfg, err = Load([]string{"--data-dir", t.TempDir(), "--push-proxy-url", "http://127.0.0.1:9000"}, env(map[string]string{"BEAMFALL_PUSH_PROXY_URL": "https://push.example.test"}))
	if err != nil || cfg.PushProxyURL != "http://127.0.0.1:9000" {
		t.Fatalf("flag = %q, %v; want the flag to win", cfg.PushProxyURL, err)
	}
	for _, bad := range []string{"http://push.example.test", "https://user:pw@push.example.test", "https://push.example.test/v1", "https://push.example.test?x=1", "push.example.test"} {
		if _, err := Load([]string{"--data-dir", t.TempDir()}, env(map[string]string{"BEAMFALL_PUSH_PROXY_URL": bad})); err == nil {
			t.Fatalf("Load accepted BEAMFALL_PUSH_PROXY_URL=%q", bad)
		}
	}
}
