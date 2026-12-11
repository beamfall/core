package graph

import (
	"context"
	"errors"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// OfflineOwnerInfo answers offlineOwner (CORE-3619, C8): the session
// Profile's owner ID and its current history token. An offline client keeps
// both with the events it records and names the token in expectedHistoryToken
// when it reports them. PackGeneration (CORE-3620, C9) is what a create names
// in expectedPackGeneration; a deletion replaces it.
type OfflineOwnerInfo struct {
	OwnerID        string `json:"ownerID"`
	HistoryToken   string `json:"historyToken"`
	PackGeneration string `json:"packGeneration"`
}

// offlineOwner returns the session Profile's owner and history token,
// creating the token on first ask. A player-bound session has no owner
// history to report into.
func (h *Handler) offlineOwner(ctx context.Context, scope auth.Scope) (OfflineOwnerInfo, error) {
	if scope.IsPlayerBound() || scope.OwnerID == "" {
		return OfflineOwnerInfo{}, clientError("offline ownership needs a Profile session")
	}
	token, err := h.store.OfflineOwner(ctx, scope.ProfileID, scope.OwnerID)
	if errors.Is(err, store.ErrHistoryOwnerGone) {
		return OfflineOwnerInfo{}, clientError("offline owner not found")
	}
	if err != nil {
		return OfflineOwnerInfo{}, err
	}
	generation, err := h.store.CurrentPackGeneration(ctx, scope.ProfileID)
	if errors.Is(err, store.ErrPackGenerationMismatch) {
		return OfflineOwnerInfo{}, clientError("offline owner not found")
	}
	if err != nil {
		return OfflineOwnerInfo{}, err
	}
	return OfflineOwnerInfo{OwnerID: string(scope.OwnerID), HistoryToken: token, PackGeneration: string(generation)}, nil
}
