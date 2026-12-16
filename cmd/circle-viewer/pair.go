package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"time"
)

type enrollment struct {
	Profile string
	Cookies map[string]string
}

func (o *owner) compat(ctx context.Context) bool {
	var d struct{ Decision string }
	return o.json(ctx, "compat/handshake", json.RawMessage(`{"surface":"core-web-ui","appVersion":"embedded","buildID":"embedded-core-web-ui-v1","coreContractRevRange":[1,1],"renderingContractRevRange":[1,1],"renderingStamps":["core-web-ui-v1"],"fixedVocabularies":[],"requestedCapabilities":["player-control"],"developerAPIMajor":0}`), &d) == nil && (d.Decision == "compatible" || d.Decision == "degraded")
}

type pendingPair struct {
	Code, RequestSecret                   string
	ExpiresInSeconds, PollIntervalSeconds int
}

func (o *owner) pendingViewer(ctx context.Context) (pendingPair, error) {
	var initial, pending pendingPair
	if err := o.json(ctx, "pairing-requests", map[string]string{"deviceName": "Beamfall Circles • Development", "platform": "web", "requestedRole": "viewer"}, &initial); err != nil || initial.RequestSecret == "" {
		return pendingPair{}, errDenied
	}
	// Core only regenerates pending requests. An already-approved LAN auto-join
	// cannot pass this step. Never collect credentials with the original secret.
	body := map[string]string{"requestSecret": initial.RequestSecret}
	if err := o.json(ctx, "pairing-requests/regenerate", body, &pending); err != nil || pending.Code == "" || pending.RequestSecret == "" || pending.RequestSecret == initial.RequestSecret {
		_ = o.json(ctx, "pairing-requests/cancel", body, &struct{}{})
		return pendingPair{}, errDenied
	}
	return pending, nil
}

// Pairing requests can only be completed by a production administrator.
// Never relay the request secret or the resulting device credentials.
func (o *owner) pair(w http.ResponseWriter, r *http.Request) bool {
	o.pairMu.Lock()
	defer o.pairMu.Unlock()
	if o.active(r.Context()) {
		return false
	}
	if o.code == "" {
		pending, err := o.pendingViewer(r.Context())
		if err != nil {
			return false
		}
		o.code = pending.Code
		// Approval continues after the browser has received the pairing code.
		go o.poll(context.WithoutCancel(r.Context()), pending.RequestSecret, pending.ExpiresInSeconds, pending.PollIntervalSeconds)
	}
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(map[string]string{"code": o.code}) == nil
}
func (o *owner) poll(parent context.Context, secret string, ttl, interval int) {
	defer func() { o.pairMu.Lock(); o.code = ""; o.pairMu.Unlock() }()
	ctx, cancel := context.WithTimeout(parent, time.Duration(min(600, ttl))*time.Second)
	defer cancel()
	timer := time.NewTicker(time.Duration(max(3, interval)) * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		res, e := o.call(ctx, "pairing-requests/poll", map[string]string{"requestSecret": secret}, "")
		if e != nil {
			continue
		}
		var result struct{ Status string }
		e = json.NewDecoder(res.Body).Decode(&result)
		if res.Body.Close() != nil {
			return
		}
		if e != nil || res.StatusCode != 200 || result.Status == "denied" {
			return
		}
		if result.Status != "approved" {
			continue
		}
		v := enrollment{Cookies: map[string]string{}}
		for _, c := range res.Cookies() {
			if c.Name == "beamfall_device" || c.Name == "beamfall_device_secret" || c.Name == "beamfall_session" {
				v.Cookies[c.Name] = c.Value
			}
		}
		if len(v.Cookies) != 3 {
			return
		}
		candidate := owner{client: o.client, endpoint: o.endpoint, cookies: v.Cookies}
		var data struct {
			CurrentSession struct {
				ProfileID, DeviceRole string
				Revealed              bool
			}
		}
		if candidate.query(ctx, "query CurrentSession { currentSession { deviceRole profileID revealed } }", map[string]string{}, &data) != nil || data.CurrentSession.DeviceRole != "viewer" || data.CurrentSession.Revealed || !candidate.compat(ctx) {
			return
		}
		v.Profile = data.CurrentSession.ProfileID
		if v.Profile == "" {
			return
		}
		b, e := json.Marshal(v)
		if e != nil || os.WriteFile("state/enrollment.tmp", b, 0600) != nil || os.Rename("state/enrollment.tmp", "state/viewer.json") != nil {
			return
		}
		o.authMu.Lock()
		o.mu.Lock()
		o.cookies = v.Cookies
		o.profile = v.Profile
		o.session = ""
		o.streams = map[string]stream{}
		o.mu.Unlock()
		o.authMu.Unlock()
		return
	}
}
