package graph

import (
	"context"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

type LibraryHealthIssueInfo struct {
	ID        string `json:"id"`
	LibraryID string `json:"libraryID"`
	Title     string `json:"title"`
	Credit    string `json:"credit,omitempty"`
	CoverURL  string `json:"coverURL,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

type LibraryHealthIssuePageInfo struct {
	Items  []LibraryHealthIssueInfo       `json:"items"`
	Counts map[store.LibraryIssueKind]int `json:"counts"`
}

func (h *Handler) libraryHealthIssues(ctx context.Context, scope auth.Scope, req request) (LibraryHealthIssuePageInfo, error) {
	kind := store.LibraryIssueKind(trimmedVariable(req, "kind"))
	if !kind.Valid() {
		return LibraryHealthIssuePageInfo{}, clientError("invalid library health issue kind")
	}
	pluginID := trimmedVariable(req, "pluginID")
	if pluginID == "" {
		return LibraryHealthIssuePageInfo{}, clientError("pluginID is required")
	}
	page, err := h.store.LibraryHealthIssues(ctx, scope.LibraryFilter(), pluginID, trimmedVariable(req, "creditRelation"), trimmedVariable(req, "creditRole"),
		kind, boundedIntVar(req, "limit", 25, 100), nonNegativeIntVar(req, "offset"))
	if err != nil {
		return LibraryHealthIssuePageInfo{}, err
	}
	out := LibraryHealthIssuePageInfo{Items: make([]LibraryHealthIssueInfo, 0, len(page.Items)), Counts: page.Counts}
	for _, item := range page.Items {
		info := LibraryHealthIssueInfo{ID: item.ID, LibraryID: string(item.LibraryID), Title: item.Title, Credit: item.Credit, Reason: item.Reason}
		if kind != store.IssueScanRefusal && kind != store.IssueMissingCover && h.artwork != nil {
			if version, ok := h.artwork.ArtworkVersion(store.MediaID(item.ID), artwork.SlotPoster); ok {
				info.CoverURL = "/api/media/artwork/" + item.ID + "/" + artwork.SlotPoster + "?v=" + version
			}
		}
		out.Items = append(out.Items, info)
	}
	return out, nil
}
