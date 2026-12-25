package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

const (
	folderArtworkUploadPattern = "/api/media/folder-artwork/upload"
	folderArtworkServePattern  = "/api/media/folder-artwork/{libraryID}/{token}"
)

type folderArtworkStore interface {
	SetFolderCoverImage(ctx context.Context, libraryID store.LibraryID, folderPath string, data []byte, filter store.LibraryFilter, now time.Time) (store.FolderMetadata, error)
	ReadFolderCoverImage(ctx context.Context, libraryID store.LibraryID, token string, filter store.LibraryFilter) ([]byte, error)
	AppendActivity(ctx context.Context, entry store.ActivityEntry) error
}

type folderArtworkLibraryPolicy interface {
	LibraryEncrypted(ctx context.Context, id store.LibraryID) (bool, error)
	LibraryRestricted(ctx context.Context, id store.LibraryID) (bool, error)
}

func (s *Server) uploadFolderArtwork(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxArtworkSlotUploadBody)
	if r.Header.Get(auth.CSRFHeader) == "" {
		writeError(w, r, http.StatusForbidden, "missing CSRF header")
		return
	}
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return
	}
	if scope.APITokenID != "" || scope.APIKeyID != "" || scope.DeviceRole != store.DeviceRoleManager {
		writeError(w, r, http.StatusForbidden, "manager session required")
		return
	}
	if scope.Profile == store.ProfileManaged {
		writeError(w, r, http.StatusForbidden, "adult profile required")
		return
	}
	if s.folderArtwork == nil {
		writeError(w, r, http.StatusServiceUnavailable, "folder artwork upload unavailable")
		return
	}
	if err := r.ParseMultipartForm(maxArtworkSlotUploadBody); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	defer r.MultipartForm.RemoveAll()
	libraryID := store.LibraryID(strings.TrimSpace(r.FormValue("libraryID")))
	folderPath := strings.TrimSpace(r.FormValue("folderPath"))
	if libraryID == "" || folderPath == "" {
		writeError(w, r, http.StatusBadRequest, "libraryID and folderPath are required")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "file is required")
		return
	}
	defer file.Close()
	if header.Size <= 0 {
		writeError(w, r, http.StatusBadRequest, "file is empty")
		return
	}
	data, err := readAndValidateArtworkImage(file)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now().UTC()
	meta, err := s.folderArtwork.SetFolderCoverImage(
		r.Context(),
		libraryID,
		folderPath,
		data,
		scope.LibraryWriteFilter(store.LibraryWriteManager),
		now,
	)
	if err != nil {
		var verr store.ValidationError
		if errors.As(err, &verr) {
			writeError(w, r, http.StatusBadRequest, string(verr))
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "folder artwork upload failed", err)
		return
	}
	_ = s.folderArtwork.AppendActivity(r.Context(), store.ActivityEntry{
		OccurredAt: now,
		Action:     store.ActivityMediaMetadataEdit,
		SessionID:  scope.SessionID,
		DeviceID:   scope.DeviceID,
		ProfileID:  scope.ProfileID,
		TargetType: "folder",
		TargetID:   meta.Path,
		LibraryID:  libraryID,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"uploaded": true,
		"coverURL": meta.CoverURL,
		"metadata": meta,
	})
}

func (s *Server) serveFolderArtwork(w http.ResponseWriter, r *http.Request) {
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return
	}
	if scope.IsScopedKey() {
		writeError(w, r, http.StatusForbidden, "folder artwork is not available to API keys")
		return
	}
	if s.folderArtwork == nil {
		http.NotFound(w, r)
		return
	}
	libraryID := store.LibraryID(strings.TrimSpace(r.PathValue("libraryID")))
	token := strings.TrimSpace(r.PathValue("token"))
	data, err := s.folderArtwork.ReadFolderCoverImage(r.Context(), libraryID, token, scope.LibraryFilter())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "folder artwork read failed", err)
		return
	}
	contentType := http.DetectContentType(data)
	cacheControl := "no-store"
	if policy, ok := s.folderArtwork.(folderArtworkLibraryPolicy); ok {
		encrypted, encErr := policy.LibraryEncrypted(r.Context(), libraryID)
		restricted, resErr := policy.LibraryRestricted(r.Context(), libraryID)
		if encErr == nil && resErr == nil && !encrypted && !restricted {
			cacheControl = "private, max-age=31536000, immutable"
		}
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", cacheControl)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
