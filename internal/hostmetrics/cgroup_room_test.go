package hostmetrics

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFixture(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCgroupMemoryRoomAt(t *testing.T) {
	cases := []struct {
		name     string
		proc     string
		files    map[string]string
		wantRoom uint64
		wantOK   bool
	}{
		{
			name:     "private namespace v2 uses root files",
			proc:     "0::/\n",
			files:    map[string]string{"memory.max": "1000\n", "memory.current": "300\n"},
			wantRoom: 700, wantOK: true,
		},
		{
			name:     "host path absent under mount falls back to root",
			proc:     "0::/docker/abc\n",
			files:    map[string]string{"memory.max": "1000\n", "memory.current": "400\n"},
			wantRoom: 600, wantOK: true,
		},
		{
			name: "systemd service limit",
			proc: "0::/system.slice/beamfall.service\n",
			files: map[string]string{
				"memory.max":              "max\n",
				"system.slice/memory.max": "max\n",
				"system.slice/beamfall.service/memory.max":     "2000\n",
				"system.slice/beamfall.service/memory.current": "500\n",
			},
			wantRoom: 1500, wantOK: true,
		},
		{
			name: "limit only on parent slice",
			proc: "0::/system.slice/beamfall.service\n",
			files: map[string]string{
				"system.slice/memory.max":                      "4000\n",
				"system.slice/memory.current":                  "1000\n",
				"system.slice/beamfall.service/memory.max":     "max\n",
				"system.slice/beamfall.service/memory.current": "200\n",
			},
			wantRoom: 3000, wantOK: true,
		},
		{
			name: "tightest of service and parent",
			proc: "0::/system.slice/beamfall.service\n",
			files: map[string]string{
				"system.slice/memory.max":                      "4000\n",
				"system.slice/memory.current":                  "3900\n",
				"system.slice/beamfall.service/memory.max":     "2000\n",
				"system.slice/beamfall.service/memory.current": "200\n",
			},
			wantRoom: 100, wantOK: true,
		},
		{
			name: "unlimited everywhere",
			proc: "0::/system.slice/beamfall.service\n",
			files: map[string]string{
				"system.slice/memory.max":                      "max\n",
				"system.slice/memory.current":                  "1\n",
				"system.slice/beamfall.service/memory.max":     "max\n",
				"system.slice/beamfall.service/memory.current": "1\n",
			},
			wantOK: false,
		},
		{
			name: "v1 layout",
			proc: "12:memory:/docker/abc\n1:name=systemd:/docker/abc\n",
			files: map[string]string{
				"memory/docker/abc/memory.limit_in_bytes": "1000\n",
				"memory/docker/abc/memory.usage_in_bytes": "250\n",
			},
			wantRoom: 750, wantOK: true,
		},
		{
			name: "v1 unlimited",
			proc: "4:cpu,memory:/svc\n",
			files: map[string]string{
				"memory/memory.limit_in_bytes":     "9223372036854771712\n",
				"memory/memory.usage_in_bytes":     "5\n",
				"memory/svc/memory.limit_in_bytes": "9223372036854771712\n",
				"memory/svc/memory.usage_in_bytes": "5\n",
			},
			wantOK: false,
		},
		{
			name:     "usage at or above limit is zero room",
			proc:     "0::/svc\n",
			files:    map[string]string{"svc/memory.max": "1000\n", "svc/memory.current": "1200\n"},
			wantRoom: 0, wantOK: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			sysfs := filepath.Join(dir, "sys")
			writeFixture(t, sysfs, tc.files)
			proc := filepath.Join(dir, "cgroup")
			writeFixture(t, dir, map[string]string{"cgroup": tc.proc})
			room, ok := cgroupMemoryRoomAt(proc, sysfs)
			if ok != tc.wantOK || room != tc.wantRoom {
				t.Fatalf("got (%d, %v), want (%d, %v)", room, ok, tc.wantRoom, tc.wantOK)
			}
		})
	}
}

func TestCgroupMemoryRoomAtMissingProc(t *testing.T) {
	if _, ok := cgroupMemoryRoomAt(filepath.Join(t.TempDir(), "none"), t.TempDir()); ok {
		t.Fatal("missing /proc/self/cgroup must not be ok")
	}
}
