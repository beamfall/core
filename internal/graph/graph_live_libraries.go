package graph

import (
	"context"
	"errors"
	"strings"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// liveStoreAdmittedSensitivity is the one plugin store sensitivity the
// CORE-243 policy admits to the generic Live TV surface of a store client:
// the provider stays out of the client binary, while lawful playback of the
// normalized Library the owner configured is not suppressed.
const liveStoreAdmittedSensitivity = "acquisition-adjacent"

// LiveLibraryInfo is one entry of the provider-neutral live Library
// projection (CORE-4128). It deliberately carries only the Library's ID and
// title: no plugin or provider identity, locator, origin or setup detail, so a
// store client can find an authorized live Library without reading pluginID.
type LiveLibraryInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// LiveLibraryServer reports whether the composition's live tune path has a
// provider for a Library. The app wires it only when a live-source provider
// is composed; without it the projection is empty.
type LiveLibraryServer interface {
	ServesLiveLibrary(ctx context.Context, libraryID store.LibraryID) (bool, error)
}

// SetLiveLibraryServer wires the live tune path's provider check behind the
// liveLibraries projection.
func (h *Handler) SetLiveLibraryServer(server LiveLibraryServer) {
	h.liveLibraryServer = server
}

// liveLibraries lists the Libraries the session may open in the generic Live
// TV surface. Every check fails closed: a Library is listed only when the
// session's Library filter shows it, an active, unsuppressed live-source
// bundle backs it, the tune path serves it, the session can see at least one
// of its Live Sources, and, in a store scope, its plugin is a first-party
// trusted bundle the CORE-243 policy admits.
func (h *Handler) liveLibraries(ctx context.Context, scope auth.Scope) ([]LiveLibraryInfo, error) {
	infos := []LiveLibraryInfo{}
	if h.liveLibraryServer == nil || h.store == nil {
		return infos, nil
	}
	filter := scope.LibraryFilter()
	libraries, err := h.store.Libraries(ctx, filter)
	if err != nil {
		return nil, err
	}
	storeScope := isAppStoreSurfaceScope(scope)
	for _, library := range libraries {
		if library.PluginID == nil || !h.pluginDeclaresLiveSource(*library.PluginID) {
			continue
		}
		if storeScope && !h.liveLibraryStoreAdmitted(*library.PluginID) {
			continue
		}
		served, err := h.liveLibraryServer.ServesLiveLibrary(ctx, library.ID)
		if err != nil {
			return nil, err
		}
		if !served {
			continue
		}
		visible, err := h.liveLibraryHasVisibleSource(ctx, filter, library.ID)
		if err != nil {
			return nil, err
		}
		if !visible {
			continue
		}
		infos = append(infos, LiveLibraryInfo{ID: string(library.ID), Title: library.Title})
	}
	return infos, nil
}

// liveLibraryStoreAdmitted applies the store-scope check: the plugin must be
// official-signed (and first-party trusted when its standing is known), and
// its store sensitivity must be empty or the one category CORE-243 admits.
// Any other or unknown sensitivity removes the Library.
func (h *Handler) liveLibraryStoreAdmitted(pluginID string) bool {
	officialSigned, provenance, trustState, sensitivity := h.pluginSurfaceStanding(pluginID)
	if sensitivity = strings.TrimSpace(sensitivity); sensitivity != "" && sensitivity != liveStoreAdmittedSensitivity {
		return false
	}
	return isAppStoreSafeSurface(pluginID, officialSigned, provenance, trustState, "")
}

// liveLibraryHasVisibleSource reports whether the session can see at least
// one Live Source in the Library, reading a single row. A lineup replaced
// during both attempts is treated as empty rather than guessed at.
func (h *Handler) liveLibraryHasVisibleSource(ctx context.Context, filter store.LibraryFilter, libraryID store.LibraryID) (bool, error) {
	for range 2 {
		page, err := h.store.LiveSourcesPage(ctx, filter, libraryID, 0, "", 1)
		if errors.Is(err, store.ErrLiveSnapshotChanged) {
			continue
		}
		if err != nil {
			return false, err
		}
		return len(page.Sources) > 0, nil
	}
	return false, nil
}
