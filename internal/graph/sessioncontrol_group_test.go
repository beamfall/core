package graph

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func groupControlPost(t *testing.T, h *Handler, target, command, groupID string, authorize func(*http.Request)) []graphError {
	t.Helper()
	body := `{"query":"mutation C($sessionID: String!, $command: String!, $groupID: String){ controlSession(sessionID:$sessionID, command:$command, groupID:$groupID){ sessionID command } }",` +
		`"variables":{"sessionID":"` + target + `","command":"` + command + `","groupID":"` + groupID + `"}}`
	_, errs := post(t, h, body, authorize)
	return errs
}

// TestControlSessionGroupCommandsReachIdleSameProfileDevices is the CORE-2989
// remote join/leave: a same-Profile controller asks another device to join or
// leave an existing ambient group. The target needs no active playback, the
// payload carries the group and no Media anchor, and the command is refused
// for unknown groups, other Profiles and a missing groupID.
//
// feature:ambient-group-conductor
func TestControlSessionGroupCommandsReachIdleSameProfileDevices(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newConductorHandler(st, time.Unix(1_700_000_000, 0).UTC())
	groupID := formGroupID(t, h, authorizeViewer)

	for _, command := range []string{store.SessionCommandJoinGroup, store.SessionCommandLeaveGroup} {
		if errs := groupControlPost(t, h, "session-default", command, groupID, authorizeManager); len(errs) != 0 {
			t.Fatalf("controlSession(%s) errors = %#v", command, errs)
		}
	}
	events, err := st.ReadEventOutbox(t.Context(), 0, 256)
	if err != nil {
		t.Fatalf("ReadEventOutbox: %v", err)
	}
	var commands []string
	for _, e := range events {
		if e.AggregateType != store.OutboxAggregateSession || e.Kind != store.SessionControlKind {
			continue
		}
		var p store.SessionControlPayload
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		if e.AggregateID != "session-default" || p.GroupID != groupID || p.MediaID != "" ||
			len(p.PlayingMediaIDs) != 0 || p.ProfileID != "profile-default" {
			t.Errorf("group control event = %s %#v", e.AggregateID, p)
		}
		commands = append(commands, p.Command)
	}
	if len(commands) != 2 || commands[0] != "join-group" || commands[1] != "leave-group" {
		t.Fatalf("group control commands = %v, want join-group then leave-group", commands)
	}

	for _, tc := range []struct {
		name, target, command, groupID, want string
		authorize                            func(*http.Request)
	}{
		{"unknown group", "session-default", "join-group", "group-missing", "unknown group", authorizeManager},
		{"missing groupID", "session-default", "join-group", "", "join-group requires groupID", authorizeManager},
		{"other Profile", "session-default", "join-group", groupID, "unknown session", authorizeManaged},
		{"stray groupID", "session-default", "pause", groupID, "pause does not take that argument", authorizeManager},
	} {
		errs := groupControlPost(t, h, tc.target, tc.command, tc.groupID, tc.authorize)
		if len(errs) == 0 || errs[0].Message != tc.want {
			t.Errorf("%s: errors = %#v, want %q", tc.name, errs, tc.want)
		}
	}
}
