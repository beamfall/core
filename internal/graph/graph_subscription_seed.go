package graph

import (
	"context"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/ingest"
	"github.com/beamfall/core/internal/store"
)

// Seed from folder (CORE-2964): a Manager points the seed job at a folder of
// earlier feed downloads inside a Library root, then reviews the proposed
// shows the job could not accept on its own. The job, the matcher and the
// per-folder outcome rows live in internal/ingest and internal/store; these
// fields only start a seed, list the outcomes and record a review decision.
// Files are never moved or deleted.

// SubscriptionSeeder commits a reviewed seed folder (ingest.Seeder).
type SubscriptionSeeder interface {
	Accept(ctx context.Context, libraryID store.LibraryID, folder, feedURL string) (store.SeedFolder, error)
}

// SeedFolderInfo is one evaluated seed folder. ProposedFeedURL may carry
// private-feed credentials, like SubscriptionInfo.FeedURL, so it reaches only
// the Manager surface and is never logged.
type SeedFolderInfo struct {
	LibraryID       string `json:"libraryID"`
	Folder          string `json:"folder"`
	State           string `json:"state"`
	ProposedFeedURL string `json:"proposedFeedURL"`
	ProposedTitle   string `json:"proposedTitle"`
	SubscriptionID  string `json:"subscriptionID"`
	FileCount       int    `json:"fileCount"`
	StrongCount     int    `json:"strongCount"`
	MatchedCount    int    `json:"matchedCount"`
	UnmatchedCount  int    `json:"unmatchedCount"`
	DuplicateCount  int    `json:"duplicateCount"`
	UpdatedAt       string `json:"updatedAt"`
}

func seedFolderInfo(f store.SeedFolder) SeedFolderInfo {
	unmatched := f.FileCount - f.MatchedCount - f.DuplicateCount
	if unmatched < 0 {
		unmatched = 0
	}
	return SeedFolderInfo{
		LibraryID:       string(f.LibraryID),
		Folder:          f.Folder,
		State:           string(f.State),
		ProposedFeedURL: f.ProposedFeedURL,
		ProposedTitle:   f.ProposedTitle,
		SubscriptionID:  string(f.SubscriptionID),
		FileCount:       f.FileCount,
		StrongCount:     f.StrongCount,
		MatchedCount:    f.MatchedCount,
		UnmatchedCount:  unmatched,
		DuplicateCount:  f.DuplicateCount,
		UpdatedAt:       f.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// seedLibrary reads and checks the libraryID variable.
func (h *Handler) seedLibrary(ctx context.Context, scope auth.Scope, req request) (store.LibraryID, error) {
	libraryID := store.LibraryID(trimmedVariable(req, "libraryID"))
	if libraryID == "" {
		return "", clientError("libraryID is required")
	}
	visible, err := h.visibleSubscriptionLibrary(ctx, scope, libraryID)
	if err != nil {
		return "", err
	}
	if !visible {
		return "", clientError("unknown library")
	}
	return libraryID, nil
}

// seedLibraryFolder reads libraryID and a seedable folder path.
func (h *Handler) seedLibraryFolder(ctx context.Context, scope auth.Scope, req request) (store.LibraryID, string, error) {
	libraryID, err := h.seedLibrary(ctx, scope, req)
	if err != nil {
		return "", "", err
	}
	folder, err := h.store.SeedFolderPath(ctx, libraryID, trimmedVariable(req, "folder"))
	if err != nil {
		return "", "", err
	}
	return libraryID, folder, nil
}

// seedSubscriptionFolder queues the seed job for one folder (Manager). A
// seed of the same folder already queued is returned instead of a second.
func (h *Handler) seedSubscriptionFolder(ctx context.Context, scope auth.Scope, req request) (JobInfo, error) {
	libraryID, folder, err := h.seedLibraryFolder(ctx, scope, req)
	if err != nil {
		return JobInfo{}, err
	}
	job, err := ingest.NewSeedJob(libraryID, folder, time.Now().UTC())
	if err != nil {
		return JobInfo{}, err
	}
	created, err := h.store.EnqueueJob(ctx, job)
	if err != nil {
		return JobInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivitySubscriptionSeed, "library", string(libraryID), libraryID); err != nil {
		return JobInfo{}, err
	}
	return h.jobInfo(ctx, scope, created), nil
}

// subscriptionSeedFolders lists a Library's evaluated seed folders by path,
// accepted, pending and skipped alike: the review list (Manager).
func (h *Handler) subscriptionSeedFolders(ctx context.Context, scope auth.Scope, req request) ([]SeedFolderInfo, error) {
	libraryID, err := h.seedLibrary(ctx, scope, req)
	if err != nil {
		return nil, err
	}
	folders, err := h.store.SubscriptionSeedFolders(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	infos := make([]SeedFolderInfo, len(folders))
	for i, folder := range folders {
		infos[i] = seedFolderInfo(folder)
	}
	return infos, nil
}

// acceptSubscriptionSeedFolder commits a pending folder to feedURL, or to the
// proposed feed when feedURL is blank (Manager review decision).
func (h *Handler) acceptSubscriptionSeedFolder(ctx context.Context, scope auth.Scope, req request) (SeedFolderInfo, error) {
	libraryID, folder, err := h.seedLibraryFolder(ctx, scope, req)
	if err != nil {
		return SeedFolderInfo{}, err
	}
	if h.seeder == nil {
		return SeedFolderInfo{}, clientError("seeding from a folder is not available on this server")
	}
	existing, ok, err := h.store.SubscriptionSeedFolder(ctx, libraryID, folder)
	if err != nil {
		return SeedFolderInfo{}, err
	}
	if !ok || existing.State != store.SeedFolderPending {
		return SeedFolderInfo{}, clientError("no pending seed folder at that path")
	}
	feedURL := strings.TrimSpace(trimmedVariable(req, "feedURL"))
	if feedURL == "" {
		feedURL = existing.ProposedFeedURL
	}
	if feedURL == "" {
		return SeedFolderInfo{}, clientError("feedURL is required")
	}
	accepted, err := h.seeder.Accept(ctx, libraryID, folder, feedURL)
	if err != nil {
		return SeedFolderInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivitySubscriptionSeed, "library", string(libraryID), libraryID); err != nil {
		return SeedFolderInfo{}, err
	}
	return h.seedFolderAfter(ctx, libraryID, folder, accepted)
}

// skipSubscriptionSeedFolder sets a pending folder aside (Manager review
// decision); its files stay plain Library audio.
func (h *Handler) skipSubscriptionSeedFolder(ctx context.Context, scope auth.Scope, req request) (SeedFolderInfo, error) {
	libraryID, folder, err := h.seedLibraryFolder(ctx, scope, req)
	if err != nil {
		return SeedFolderInfo{}, err
	}
	if err := h.store.SkipSubscriptionSeedFolder(ctx, libraryID, folder, time.Now().UTC()); err != nil {
		return SeedFolderInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivitySubscriptionSeed, "library", string(libraryID), libraryID); err != nil {
		return SeedFolderInfo{}, err
	}
	return h.seedFolderAfter(ctx, libraryID, folder, store.SeedFolder{})
}

// seedFolderAfter rereads a folder's stored outcome, falling back to the
// outcome the caller already holds.
func (h *Handler) seedFolderAfter(ctx context.Context, libraryID store.LibraryID, folder string, fallback store.SeedFolder) (SeedFolderInfo, error) {
	row, ok, err := h.store.SubscriptionSeedFolder(ctx, libraryID, folder)
	if err != nil {
		return SeedFolderInfo{}, err
	}
	if !ok {
		row = fallback
	}
	return seedFolderInfo(row), nil
}
