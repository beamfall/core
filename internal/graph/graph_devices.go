package graph

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// Device administration, graph half. Admin-Session-gated reads and
// mutations the Console uses to see and revoke enrolled browsers/devices. The
// redeem (enroll), self-promote, and pairing-code mint flows live elsewhere
// (REST); this file is the operator-facing administration over already-enrolled
// devices: the device LIST and REVOKE-ALL. Single-device revoke is revokeDevice
// (graph_livesessions.go). Gated on scope.Admin in the execute() dispatch.

// DeviceInfo is one enrolled device on the wire. The device secret
// hash is a CREDENTIAL and is NEVER serialized — only the operator-meaningful
// identity, role, revoked state, and whether this is the requesting browser.
type DeviceInfo struct {
	DeviceID string `json:"deviceID"`
	Name     string `json:"name"`
	// Role is the device capability class: "viewer" or "manager" (store.DeviceRole).
	Role string `json:"role"`
	// Revoked is true once the device credential has been revoked.
	Revoked bool `json:"revoked"`
	// Current is true for the device making this request — the Console must never
	// offer to revoke the operator's own browser (that would lock them out).
	Current bool `json:"current"`
	// SignedIn is false once the device has no session left, e.g. a browser
	// that signed out: it is not revoked but must enroll again (CORE-1607).
	SignedIn bool `json:"signedIn"`
	// PlayerProfileID, PlayerDisplayName, and PlayerBindingGeneration expose
	// the durable player binding for Console administration (ADR-0240 D2).
	PlayerProfileID         string `json:"playerProfileID,omitempty"`
	PlayerDisplayName       string `json:"playerDisplayName,omitempty"`
	PlayerBindingGeneration int    `json:"playerBindingGeneration,omitempty"`
}

func deviceInfo(d store.Device, current, signedIn bool) DeviceInfo {
	return DeviceInfo{
		DeviceID:                string(d.ID),
		Name:                    d.Name,
		Role:                    string(d.Role),
		Revoked:                 d.Revoked,
		Current:                 current,
		SignedIn:                signedIn,
		PlayerProfileID:         string(d.PlayerProfileID),
		PlayerDisplayName:       d.PlayerDisplayName,
		PlayerBindingGeneration: d.PlayerBindingGeneration,
	}
}

// devices lists every enrolled device for the Console administration list. The
// secret hash is dropped at the boundary; `current` marks the requesting device.
func (h *Handler) devices(ctx context.Context, scope auth.Scope) ([]DeviceInfo, error) {
	list, err := h.store.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	signedIn, err := h.store.SignedInDeviceIDs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DeviceInfo, 0, len(list))
	for _, d := range list {
		out = append(out, deviceInfo(d, d.ID == scope.DeviceID, signedIn[d.ID]))
	}
	return out, nil
}

func (h *Handler) setDeviceRole(ctx context.Context, scope auth.Scope, req request) (DeviceInfo, error) {
	deviceID := store.DeviceID(trimmedVariable(req, "deviceID"))
	role := store.DeviceRole(trimmedVariable(req, "role"))
	if deviceID == "" {
		return DeviceInfo{}, clientError("deviceID is required")
	}
	if deviceID == scope.DeviceID {
		return DeviceInfo{}, clientError("cannot change the current device role")
	}
	device, err := h.store.SetDeviceRole(ctx, deviceID, role)
	if err != nil {
		return DeviceInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityDeviceRole, "device", string(deviceID), ""); err != nil {
		return DeviceInfo{}, err
	}
	signedIn, err := h.store.SignedInDeviceIDs(ctx)
	if err != nil {
		return DeviceInfo{}, err
	}
	return deviceInfo(device, false, signedIn[device.ID]), nil
}

// RevokeAllDevicesResult reports how many devices were revoked and how many
// in-flight transcodes were aborted across them (ADR-0081 revoke-all).
type RevokeAllDevicesResult struct {
	RevokedCount      int `json:"revokedCount"`
	TranscodesAborted int `json:"transcodesAborted"`
}

const deviceSessionLookupTimeout = 5 * time.Second

// revokeAllDevices revokes every enrolled device EXCEPT the requesting one (the
// operator's own browser is never revoked from here — that would lock them
// out). The Revoked flag fails the device's next per-event scope re-evaluation
// and allows playback cleanup to be retried. Playback receives the stop signal
// before each audit. Per-device errors are returned together after the remaining
// devices are processed and all teardowns finish. Admin-gated by the caller.
func (h *Handler) revokeAllDevices(ctx context.Context, scope auth.Scope) (RevokeAllDevicesResult, error) {
	list, err := h.store.ListDevices(ctx)
	if err != nil {
		return RevokeAllDevicesResult{}, err
	}
	result := RevokeAllDevicesResult{}
	var revocationErrors []error
	var teardowns sync.WaitGroup
	for _, d := range list {
		if d.ID == scope.DeviceID {
			continue
		}
		if !d.Revoked {
			if err := h.store.RevokeDevice(ctx, d.ID); err != nil {
				revocationErrors = append(revocationErrors, err)
				continue
			}
			result.RevokedCount++
		}
		if h.offlinePacks != nil {
			if err := h.offlinePacks.InvalidateDevice(context.WithoutCancel(ctx), d.ID); err != nil {
				revocationErrors = append(revocationErrors, err)
			}
		}

		if h.transcodeTerminator != nil {
			// The durable revoke fences renewal. Resolve sessions here so a renewal
			// during an earlier device's audit is visible to playback.
			lookupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deviceSessionLookupTimeout)
			sessionIDs, err := h.deviceTranscodeSessionIDs(lookupCtx, d.ID)
			cancel()
			if err != nil {
				revocationErrors = append(revocationErrors, err)
			}
			// Device matching still cuts off tagged playback if the lookup failed.
			aborted, wait := h.transcodeTerminator.RevokeDeviceTranscodes(d.ID, sessionIDs)
			result.TranscodesAborted += aborted
			teardowns.Go(wait)
		}
		if !d.Revoked {
			auditCtx, cancel := postDispatchAuditContext(ctx)
			auditErr := h.logActivity(auditCtx, scope, store.ActivityDeviceRevoke, "device", string(d.ID), "")
			cancel()
			if auditErr != nil {
				revocationErrors = append(revocationErrors, auditErr)
			}
		}
	}
	teardowns.Wait()
	return result, errors.Join(revocationErrors...)
}
