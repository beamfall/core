package qbittorrent

import (
	"context"
	"path/filepath"
	"strings"
)

// Source is the source-adapter seam. The ingest orchestrator
// consumes completed download Items from a Source without knowing whether they
// came from the qBittorrent Web API, a watch-folder, or *arr coordination —
// later adapters land by implementing this interface, no redesign.
//
// Per ADR-0016 the interface is defined here at the consumer; the qBittorrent
// adapter (qbtSource) is the v1 implementation.
type Source interface {
	// Categories returns the routing keys the Source can label items with, so
	// the operator's category->Library map can be validated against reality.
	Categories(ctx context.Context) ([]string, error)
	// CompletedItems returns every completed download the Source knows about.
	// Completion is the Source's own truth (qBittorrent reports it directly);
	// the orchestrator never guesses when a download is done.
	CompletedItems(ctx context.Context) ([]Item, error)
}

// Item is a completed download offered by a Source: the routing key, the parse
// hint, the idempotency key, and the on-disk payload to relocate.
type Item struct {
	// ID is the stable idempotency key (the torrent info-hash for qBittorrent).
	// Restarts never re-import a processed ID (§5).
	ID string
	// ReleaseName is the parseable release name — the primary Parse Hint (§4).
	ReleaseName string
	// Category is the routing key (§3); empty means uncategorized -> unrouted.
	Category string
	// ContentPath is the absolute path to the payload: a single file, or a
	// directory for multi-file downloads.
	ContentPath string
	// SavePath is the torrent's save directory. Member RelPaths are relative to
	// it and already include the torrent's root folder, if any. Empty means
	// RelPaths are taken relative to ContentPath.
	SavePath string
	// Files are the payload's member files (relative to SavePath, or to
	// ContentPath when SavePath is empty). Empty for single-file payloads.
	Files []ItemFile
	// FileListErr is set when this torrent's member-file lookup failed. The
	// Item is offered without a payload listing and must be retried on a later
	// pass, never imported from a partial list; it affects no other Item.
	FileListErr error
	// loadFiles fetches the member-file list on demand. Ingest calls it only
	// for an Item it will actually process, so already-processed torrents cost
	// no per-poll request. Nil means Files and FileListErr are already set.
	loadFiles func(context.Context) ([]ItemFile, error)
}

// ItemFile is one member file of a multi-file Item.
type ItemFile struct {
	// RelPath is the file path relative to the Item's SavePath (including the
	// torrent root folder, e.g. "Root/ep1.mkv").
	RelPath string
	// Size is the file size in bytes.
	Size int64
}

// qbtSource adapts a qBittorrent Client to the Source seam.
type qbtSource struct {
	client *Client
}

// NewSource wraps a Client as a Source.
func NewSource(client *Client) Source {
	return &qbtSource{client: client}
}

func (s *qbtSource) Categories(ctx context.Context) ([]string, error) {
	categories, err := s.client.Categories(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(categories))
	for _, category := range categories {
		names = append(names, category.Name)
	}
	return names, nil
}

func (s *qbtSource) CompletedItems(ctx context.Context) ([]Item, error) {
	torrents, err := s.client.CompletedTorrents(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]Item, 0, len(torrents))
	for _, torrent := range torrents {
		// Defensive: trust the "completed" filter but skip anything that does
		// not actually report full progress — an in-flight payload must never
		// be hardlinked.
		if torrent.Progress < 1 {
			continue
		}
		item := Item{
			ID:          strings.ToLower(strings.TrimSpace(torrent.Hash)),
			ReleaseName: torrent.Name,
			Category:    strings.TrimSpace(torrent.Category),
			ContentPath: filepath.Clean(torrent.ContentPath),
		}
		if sp := strings.TrimSpace(torrent.SavePath); sp != "" {
			item.SavePath = filepath.Clean(sp)
		}
		if item.ID == "" || item.ContentPath == "" || item.ContentPath == "." {
			continue
		}
		// Member files only matter for multi-file (directory) payloads. Defer
		// the request: ingest loads them after the ledger check, so a torrent
		// that is already processed is never listed.
		hash := torrent.Hash
		item.loadFiles = func(ctx context.Context) ([]ItemFile, error) {
			files, err := s.client.TorrentFiles(ctx, hash)
			if err != nil {
				return nil, err
			}
			if len(files) <= 1 {
				return nil, nil
			}
			out := make([]ItemFile, 0, len(files))
			for _, file := range files {
				out = append(out, ItemFile{RelPath: file.Name, Size: file.Size})
			}
			return out, nil
		}
		items = append(items, item)
	}
	return items, nil
}
