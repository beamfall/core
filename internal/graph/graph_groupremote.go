package graph

import (
	"context"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/conductor"
	"github.com/beamfall/core/internal/store"
)

// controlGroupSlides is transitionGroup with a slideAction (CORE-2990): the
// Ambient remote skips, pauses, resumes or hides on a group's slide timeline,
// or reads the showing slide ("current", which broadcasts nothing).
// Any session of the group's Profile may send it, without joining the group;
// item names what to hide when the group does not know the showing item.
func (h *Handler) controlGroupSlides(ctx context.Context, scope auth.Scope, groupID, action string, item store.MediaID) (GroupTransitionResult, error) {
	transition, err := h.conductor.ControlSlides(groupID, scope.ProfileID, conductor.SlideAction(action), item)
	if err != nil {
		return GroupTransitionResult{}, conductorClientError(err)
	}
	result := GroupTransitionResult{
		GroupID:     groupID,
		Item:        string(transition.Item),
		PresentAtMS: transition.PresentAt.UnixMilli(),
	}
	if conductor.SlideAction(action) == conductor.SlideCurrent {
		return result, nil
	}
	if err := h.broadcastTransition(ctx, groupID, scope.ProfileID, transition); err != nil {
		return GroupTransitionResult{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityGroupControl, "group", groupID, ""); err != nil {
		return GroupTransitionResult{}, err
	}
	return result, nil
}

// slideItemsFromVariables reads the optional slideItems list: the Media each
// slide of the sequence shows, in order, so the group can tell the remote what
// is showing. The Conductor bounds its length.
func slideItemsFromVariables(req request) ([]store.MediaID, error) {
	raw, present := req.Variables["slideItems"]
	if !present || raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok || len(list) > conductor.MaxSlideItems {
		return nil, clientError("slideItems must be a list of at most 1000 media IDs")
	}
	items := make([]store.MediaID, len(list))
	for i, v := range list {
		id, ok := v.(string)
		if !ok || id == "" {
			return nil, clientError("slideItems must be a list of at most 1000 media IDs")
		}
		items[i] = store.MediaID(id)
	}
	return items, nil
}

func mediaIDStrings(ids []store.MediaID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = string(id)
	}
	return out
}
