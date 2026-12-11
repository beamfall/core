package graph

import (
	"context"

	"github.com/beamfall/core/internal/redact"
)

// Console server logs (CORE-1716). An admin reads the most recent server log
// lines without shell access to the host. The lines are redacted before they
// are kept (tokens, secrets, home-directory user names, emails and IP
// addresses; see internal/redact), and paths inside a Library root are
// removed as they are read (CORE-2015), so nothing sensitive crosses the wire.
// The field is Admin-Session gated in execute().

// ServerLogSource is the in-memory log tail behind the console field.
type ServerLogSource interface {
	Lines(limit int) []string
	Capacity() int
}

// SetServerLogs wires the log tail the operator logger tees into.
func (h *Handler) SetServerLogs(source ServerLogSource) {
	h.serverLogSource = source
}

// ServerLogsInfo is the recent-lines read on the wire.
type ServerLogsInfo struct {
	// Available is false when this server keeps no log tail (an embedded
	// build or a test harness); Lines is then empty.
	Available bool `json:"available"`
	// Capacity is how many lines the server keeps.
	Capacity int `json:"capacity"`
	// Lines are the most recent redacted log lines, oldest first.
	Lines []string `json:"lines"`
}

// serverLogsMaxLimit caps one read at the default ring size.
const serverLogsMaxLimit = 2000

func (h *Handler) serverLogs(ctx context.Context, req request) (ServerLogsInfo, error) {
	if h.serverLogSource == nil {
		return ServerLogsInfo{Lines: []string{}}, nil
	}
	limit := boundedIntVar(req, "limit", serverLogsMaxLimit, serverLogsMaxLimit)
	lines, err := h.filteredServerLogs(ctx, limit, serverLogFilterFrom(req))
	if err != nil {
		return ServerLogsInfo{}, err
	}
	return ServerLogsInfo{Available: true, Capacity: h.serverLogSource.Capacity(), Lines: lines}, nil
}

// libraryPathScrubber returns a func that removes paths inside any Library
// root from a kept log line. Kept lines are redacted when written, but Library
// roots change at run time, so their paths are removed as lines are read. It
// fails closed: when the roots cannot be read, no line is returned.
func (h *Handler) libraryPathScrubber(ctx context.Context) (func(string) string, error) {
	if h.store == nil {
		return func(line string) string { return line }, nil
	}
	roots, err := h.store.AllLibraryRoots(ctx)
	if err != nil {
		return nil, err
	}
	return func(line string) string { return redact.LibraryPaths(line, roots) }, nil
}
