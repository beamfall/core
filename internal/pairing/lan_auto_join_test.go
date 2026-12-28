package pairing

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// lanJoin is a request from a strict local-network origin, as the server's
// LAN Viewer auto-join test marks it.
func (h *deviceRequestHarness) lanJoin(source string, role string) (DeviceRequestResponse, error) {
	return h.service.RequestDevicePairing(context.Background(), DeviceRequest{
		DeviceName: "Kitchen TV", RequestedRole: role, RemoteAddr: source, IsLAN: true, LANAutoJoinOrigin: true,
	})
}

func (h *deviceRequestHarness) lanPoll(secret, source string, origin bool) (DevicePollResponse, error) {
	return h.service.PollDevicePairing(context.Background(), DevicePollRequest{
		RequestSecret: secret, RemoteAddr: source, IsLAN: true, LANAutoJoinOrigin: origin,
	})
}

// newLANAutoJoinHarness is a device-request harness with an owner Profile,
// so LAN Viewer auto-join has a Profile to land devices on.
func newLANAutoJoinHarness(t *testing.T) *deviceRequestHarness {
	t.Helper()
	h := newDeviceRequestHarness(t)
	if err := h.st.SetProfileOwner(context.Background(), "profile-default"); err != nil {
		t.Fatal(err)
	}
	setLANViewerAutoJoin(t, h, true)
	return h
}

func setLANViewerAutoJoin(t *testing.T, h *deviceRequestHarness, on bool) {
	t.Helper()
	if _, err := h.st.SetConsoleConfig(context.Background(), store.ConsoleConfigPatch{LANViewerAutoJoin: &on}, h.now); err != nil {
		t.Fatal(err)
	}
}

func lanAutoJoinAudits(t *testing.T, st *store.Store) []store.ActivityEntry {
	t.Helper()
	var out []store.ActivityEntry
	for _, entry := range activityEntries(t, st) {
		if entry.Action == store.ActivityLANAutoJoin {
			out = append(out, entry)
		}
	}
	return out
}

func TestLANViewerAutoJoinEnrollsALANViewerAndAuditsIt(t *testing.T) {
	h := newLANAutoJoinHarness(t)
	ctx := context.Background()
	owner, err := h.st.OwnerProfile(ctx)
	if err != nil {
		t.Fatalf("OwnerProfile: %v", err)
	}
	req, err := h.lanJoin("192.168.1.40:5000", "")
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := h.service.ListDeviceRequests(ctx, h.admin()); len(list.Requests) != 0 {
		t.Fatalf("auto-approved request still listed as pending: %+v", list)
	}
	polled, err := h.lanPoll(req.RequestSecret, "192.168.1.40:5001", true)
	if err != nil || polled.Status != DeviceRequestApproved || polled.Enrollment == nil {
		t.Fatalf("poll = %+v, %v; want an enrollment", polled, err)
	}
	got := *polled.Enrollment
	if got.DeviceRole != string(store.DeviceRoleViewer) || got.ProfileID != string(owner.ID) {
		t.Fatalf("enrollment = %+v; want Viewer on the owner Profile", got)
	}
	audits := lanAutoJoinAudits(t, h.st)
	if len(audits) != 1 || string(audits[0].DeviceID) != got.DeviceID || audits[0].TargetType != "origin" || audits[0].TargetID != "192.168.1.40" {
		t.Fatalf("audit = %+v; want one entry naming the device and its origin", audits)
	}
}

func TestLANViewerAutoJoinIsOffByDefault(t *testing.T) {
	h := newDeviceRequestHarness(t)
	cfg, err := h.st.ConsoleConfig(context.Background())
	if err != nil || cfg.LANViewerAutoJoin {
		t.Fatalf("default LANViewerAutoJoin = %v, %v; want off", cfg.LANViewerAutoJoin, err)
	}
}

func TestLANViewerAutoJoinRefusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*deviceRequestHarness)
		req   DeviceRequest
	}{
		{name: "not a strict LAN origin", req: DeviceRequest{DeviceName: "TV", RemoteAddr: "192.168.1.41:5000", IsLAN: true}},
		{name: "remote or relayed", req: DeviceRequest{DeviceName: "TV", RemoteAddr: "203.0.113.9:5000", IsLAN: false, LANAutoJoinOrigin: true}},
		{name: "manager role", req: DeviceRequest{DeviceName: "TV", RequestedRole: "manager", RemoteAddr: "192.168.1.42:5000", IsLAN: true, LANAutoJoinOrigin: true}},
		{name: "setting off", setup: func(h *deviceRequestHarness) { setLANViewerAutoJoin(h.t, h, false) },
			req: DeviceRequest{DeviceName: "TV", RemoteAddr: "192.168.1.43:5000", IsLAN: true, LANAutoJoinOrigin: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newLANAutoJoinHarness(t)
			if tc.setup != nil {
				tc.setup(h)
			}
			if !tc.req.IsLAN {
				// A remote request needs remote enrollment allowed to exist at all.
				enableRemoteEnrollment(t, h.st, h.now)
			}
			resp, err := h.service.RequestDevicePairing(context.Background(), tc.req)
			if err != nil {
				t.Fatal(err)
			}
			polled, err := h.service.PollDevicePairing(context.Background(), DevicePollRequest{
				RequestSecret: resp.RequestSecret, RemoteAddr: tc.req.RemoteAddr, IsLAN: tc.req.IsLAN, LANAutoJoinOrigin: tc.req.LANAutoJoinOrigin,
			})
			if err != nil || polled.Status != DeviceRequestPending || polled.Enrollment != nil {
				t.Fatalf("poll = %+v, %v; want pending", polled, err)
			}
			if list, _ := h.service.ListDeviceRequests(context.Background(), h.admin()); len(list.Requests) != 1 {
				t.Fatalf("request is not waiting for an admin: %+v", list)
			}
			if audits := lanAutoJoinAudits(t, h.st); len(audits) != 0 {
				t.Fatalf("refused request was audited as auto-joined: %+v", audits)
			}
		})
	}
}

func TestLANViewerAutoJoinRespectsTheViewerSwitch(t *testing.T) {
	h := newLANAutoJoinHarness(t)
	disableViewerPairingCodes(t, h.st, h.now)
	if _, err := h.lanJoin("192.168.1.44:5000", ""); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("LAN viewer request with Viewer codes disabled = %v, want ErrInvalidCode", err)
	}
	if audits := lanAutoJoinAudits(t, h.st); len(audits) != 0 {
		t.Fatalf("audits = %+v", audits)
	}
}

func TestLANViewerAutoJoinWithdrawnAtCollection(t *testing.T) {
	t.Run("setting turned off", func(t *testing.T) {
		h := newLANAutoJoinHarness(t)
		req, err := h.lanJoin("192.168.1.45:5000", "")
		if err != nil {
			t.Fatal(err)
		}
		setLANViewerAutoJoin(t, h, false)
		polled, err := h.lanPoll(req.RequestSecret, "192.168.1.45:5001", true)
		if err != nil || polled.Status != DeviceRequestPending || polled.Enrollment != nil {
			t.Fatalf("poll = %+v, %v; want pending", polled, err)
		}
		list, _ := h.service.ListDeviceRequests(context.Background(), h.admin())
		if len(list.Requests) != 1 {
			t.Fatalf("withdrawn request did not return to the admin: %+v", list)
		}
		// Turning the setting back on does not revive it: only an admin can.
		setLANViewerAutoJoin(t, h, true)
		if polled, _ := h.lanPoll(req.RequestSecret, "192.168.1.45:5002", true); polled.Enrollment != nil {
			t.Fatal("withdrawn auto-approval enrolled later")
		}
	})
	t.Run("collected from outside the LAN", func(t *testing.T) {
		h := newLANAutoJoinHarness(t)
		req, err := h.lanJoin("192.168.1.46:5000", "")
		if err != nil {
			t.Fatal(err)
		}
		polled, err := h.lanPoll(req.RequestSecret, "192.168.1.46:5001", false)
		if err != nil || polled.Status != DeviceRequestPending || polled.Enrollment != nil {
			t.Fatalf("poll = %+v, %v; want pending", polled, err)
		}
		if len(lanAutoJoinAudits(t, h.st)) != 0 {
			t.Fatal("collected from outside the LAN")
		}
	})
}

func TestLANViewerAutoJoinIsCappedPerSource(t *testing.T) {
	h := newLANAutoJoinHarness(t)
	source := "192.168.1.47:5000"
	for i := 0; i < maxLANAutoJoinsPerSource; i++ {
		req, err := h.lanJoin(source, "")
		if err != nil {
			t.Fatal(err)
		}
		polled, err := h.lanPoll(req.RequestSecret, source, true)
		if err != nil || polled.Enrollment == nil {
			t.Fatalf("auto-join %d = %+v, %v", i, polled, err)
		}
	}
	req, err := h.lanJoin(source, "")
	if err != nil {
		t.Fatal(err)
	}
	if polled, err := h.lanPoll(req.RequestSecret, source, true); err != nil || polled.Status != DeviceRequestPending {
		t.Fatalf("auto-join past the cap = %+v, %v; want pending", polled, err)
	}
}

func TestLANViewerAutoJoinNeedsAnOwnerProfile(t *testing.T) {
	h := newDeviceRequestHarness(t)
	setLANViewerAutoJoin(t, h, true)
	req, err := h.lanJoin("192.168.1.48:5000", "")
	if err != nil {
		t.Fatal(err)
	}
	if polled, err := h.lanPoll(req.RequestSecret, "192.168.1.48:5001", true); err != nil || polled.Status != DeviceRequestPending {
		t.Fatalf("poll with no owner Profile = %+v, %v; want pending", polled, err)
	}
}

func TestLANViewerAutoJoinIsCappedServerWide(t *testing.T) {
	h := newLANAutoJoinHarness(t)
	for i := 0; i < maxLANAutoJoinsTotal; i++ {
		source := fmt.Sprintf("192.168.1.%d:5000", 100+i)
		req, err := h.lanJoin(source, "")
		if err != nil {
			t.Fatal(err)
		}
		if polled, err := h.lanPoll(req.RequestSecret, source, true); err != nil || polled.Enrollment == nil {
			t.Fatalf("auto-join %d = %+v, %v", i, polled, err)
		}
	}
	req, err := h.lanJoin("192.168.1.200:5000", "")
	if err != nil {
		t.Fatal(err)
	}
	if polled, err := h.lanPoll(req.RequestSecret, "192.168.1.200:5000", true); err != nil || polled.Status != DeviceRequestPending {
		t.Fatalf("auto-join past the server-wide cap = %+v, %v; want pending", polled, err)
	}
}

func TestLANViewerSetupWindow(t *testing.T) {
	for _, mode := range []string{"active", "expired", "ended", "reopened"} {
		t.Run(mode, func(t *testing.T) {
			h := newLANAutoJoinHarness(t)
			setLANViewerAutoJoin(t, h, false)
			setup := func(start bool) {
				t.Helper()
				if err := h.st.SetLANViewerSetup(context.Background(), start, h.service.now); err != nil {
					t.Fatal(err)
				}
			}
			setup(true)
			h.now = h.now.Add(time.Hour - time.Second)
			setup(true) // A retried start must not extend the hour.
			req, err := h.lanJoin("192.168.1.40:5000", "")
			if err != nil {
				t.Fatal(err)
			}
			if list, err := h.service.ListDeviceRequests(context.Background(), h.admin()); err != nil || len(list.Requests) != 0 || !req.AutoApproved {
				t.Fatalf("request was not auto-approved before %s: %v", mode, err)
			}
			switch mode {
			case "expired":
				h.now = h.now.Add(time.Second)
			case "ended":
				setup(false)
			case "reopened":
				setup(false)
				setup(true)
			}
			got, err := h.lanPoll(req.RequestSecret, "192.168.1.40:5001", true)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "active" {
				if got.Enrollment == nil || got.Enrollment.DeviceRole != string(store.DeviceRoleViewer) {
					t.Fatal("missing Viewer enrollment")
				}
				setup(false)
				if len(lanAutoJoinAudits(t, h.st)) != 1 {
					t.Fatal("missing join audit")
				}
			} else if got.Status != DeviceRequestPending || got.Enrollment != nil {
				t.Fatal("stale approval was not withdrawn")
			}
		})
	}
}

func TestLANViewerSetupClockBounds(t *testing.T) {
	h := newDeviceRequestHarness(t)
	for _, offset := range []time.Duration{-time.Second, time.Hour} {
		if err := h.st.SetLANViewerSetup(context.Background(), true, h.service.now); err != nil {
			t.Fatal(err)
		}
		if h.st.LANViewerWindow(func() time.Time { return h.now.Add(offset) }) != nil || h.st.LANViewerWindow(h.service.now) != nil {
			t.Fatalf("window survived out-of-range clock %s", offset)
		}
	}
}

func TestLANViewerSetupOpensDuringRequest(t *testing.T) {
	h := newLANAutoJoinHarness(t)
	setLANViewerAutoJoin(t, h, false)
	// The initial throttle timestamp predates the administrator opening setup.
	clock := h.service.now
	opened := false
	h.service.now = func() time.Time {
		sampled := clock()
		if !opened {
			opened = true
			h.now = h.now.Add(time.Second)
			if err := h.st.SetLANViewerSetup(context.Background(), true, clock); err != nil {
				t.Fatal(err)
			}
		}
		return sampled
	}
	if _, err := h.lanJoin("192.168.1.40:5000", ""); err != nil {
		t.Fatal(err)
	}
	if !opened || h.st.LANViewerWindow(clock) == nil {
		t.Fatal("a request in progress cleared newly opened setup")
	}
}
