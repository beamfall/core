package graph

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/theme"
)

// Themes (ADR-0231, CORE-1178). Core stores each Profile's custom theme
// documents and the owner's server default, validates every write with the
// Go resolver, and answers with the contrast repairs the resolver made. The
// resolution order is D5's: the built-in base, the server-default layer, then
// the Profile's selected theme. Device adjustments and library or plugin
// accents stay on the client.
//
// The server-default layer is two documents, earliest first: the operator
// accent from the layout editor (navOverride.themeAccentColor) as an accent
// seed, then the owner's server default theme, which wins where both speak.
// An accent that is not a valid seed is ignored here, as the manifest
// already carries it verbatim.

// ThemeRepairInfo is one contrast repair the resolver made: the role and
// scheme it changed, the authored and repaired colours, and why.
type ThemeRepairInfo struct {
	Scheme string `json:"scheme"`
	Role   string `json:"role"`
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// ThemeInfo is one of the Profile's stored themes. Document is the theme as
// authored (compacted JSON); Repairs lists what the resolver changes when it
// is resolved over the current server-default layer.
type ThemeInfo struct {
	ThemeID   string            `json:"themeID"`
	Document  string            `json:"document"`
	Selected  bool              `json:"selected"`
	CreatedAt string            `json:"createdAt"`
	UpdatedAt string            `json:"updatedAt"`
	Repairs   []ThemeRepairInfo `json:"repairs"`
}

// ServerThemeInfo is the server-default layer: the owner's default theme
// document (empty when none is set), the operator accent, and the repairs
// the resolver makes to that layer over the base.
type ServerThemeInfo struct {
	Document    string            `json:"document"`
	AccentColor string            `json:"accentColor"`
	UpdatedAt   string            `json:"updatedAt"`
	Repairs     []ThemeRepairInfo `json:"repairs"`
}

// ResolvedThemeInfo is the session Profile's theme as core resolves it.
// Layers are the documents in resolution order, for clients that run their
// own resolver; Resolution is the resolver's JSON result (§9).
type ResolvedThemeInfo struct {
	ThemeID    string   `json:"themeID"`
	Layers     []string `json:"layers"`
	Resolution string   `json:"resolution"`
}

// serverThemeLayers returns the server-default layer documents in resolution
// order, with the stored default and the operator accent.
func (h *Handler) serverThemeLayers(ctx context.Context) ([]string, store.ServerTheme, string, error) {
	def, err := h.store.ServerDefaultTheme(ctx)
	if err != nil {
		return nil, store.ServerTheme{}, "", err
	}
	override, err := h.store.NavOverride(ctx, "server", nil)
	if err != nil {
		return nil, store.ServerTheme{}, "", err
	}
	accent := strings.TrimSpace(override.ThemeAccentColor)
	var layers []string
	if accent != "" {
		seed, err := json.Marshal(map[string]any{
			"schema_version": theme.SchemaVersion,
			"seeds":          map[string]string{"accent": strings.ToLower(accent)},
		})
		if err == nil && validThemeDocument(string(seed)) {
			layers = append(layers, string(seed))
		}
	}
	if def.Document != "" {
		layers = append(layers, def.Document)
	}
	return layers, def, accent, nil
}

func validThemeDocument(document string) bool {
	decoded, err := theme.Decode([]byte(document))
	return err == nil && theme.Validate(decoded) == nil
}

// resolveThemeLayers resolves stored (already validated) documents over the
// base with no device adjustments.
func resolveThemeLayers(layers []string) (theme.Result, error) {
	decoded := make([]any, len(layers))
	for i, layer := range layers {
		doc, err := theme.Decode([]byte(layer))
		if err != nil {
			return theme.Result{}, err
		}
		decoded[i] = doc
	}
	return theme.Resolve(decoded, theme.Options{})
}

func themeRepairInfos(repairs []theme.Repair) []ThemeRepairInfo {
	infos := make([]ThemeRepairInfo, len(repairs))
	for i, repair := range repairs {
		infos[i] = ThemeRepairInfo{Scheme: repair.Scheme, Role: repair.Role, From: repair.From, To: repair.To, Reason: repair.Reason}
	}
	return infos
}

// themeInfo resolves one stored theme over the server-default layer and
// reports the repairs that resolution made.
func themeInfo(t store.Theme, serverLayers []string, selectedID string) (ThemeInfo, error) {
	result, err := resolveThemeLayers(append(append([]string(nil), serverLayers...), t.Document))
	if err != nil {
		return ThemeInfo{}, err
	}
	return ThemeInfo{
		ThemeID:   t.ID,
		Document:  t.Document,
		Selected:  t.ID == selectedID,
		CreatedAt: t.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: t.UpdatedAt.UTC().Format(time.RFC3339),
		Repairs:   themeRepairInfos(result.Repairs),
	}, nil
}

// themes lists the session Profile's stored themes, oldest first.
func (h *Handler) themes(ctx context.Context, scope auth.Scope) ([]ThemeInfo, error) {
	serverLayers, _, _, err := h.serverThemeLayers(ctx)
	if err != nil {
		return nil, err
	}
	stored, err := h.store.Themes(ctx, scope.ProfileID)
	if err != nil {
		return nil, err
	}
	selected, _, err := h.store.SelectedTheme(ctx, scope.ProfileID)
	if err != nil {
		return nil, err
	}
	infos := make([]ThemeInfo, 0, len(stored))
	for _, t := range stored {
		info, err := themeInfo(t, serverLayers, selected.ID)
		if err != nil {
			return nil, err
		}
		infos = append(infos, info)
	}
	return infos, nil
}

// saveTheme creates a theme for the session Profile, or replaces one it owns
// when themeID is given. Schema failures are rejected with the resolver's
// reason; contrast failures are stored as authored and reported as repairs.
// Managed Profiles may author and pick themes (D6: display, not content).
func (h *Handler) saveTheme(ctx context.Context, scope auth.Scope, req request) (ThemeInfo, error) {
	saved, err := h.store.SaveTheme(ctx, scope.ProfileID, trimmedVariable(req, "themeID"), stringVar(req, "document"), time.Now().UTC())
	if err != nil {
		return ThemeInfo{}, err
	}
	serverLayers, _, _, err := h.serverThemeLayers(ctx)
	if err != nil {
		return ThemeInfo{}, err
	}
	selected, _, err := h.store.SelectedTheme(ctx, scope.ProfileID)
	if err != nil {
		return ThemeInfo{}, err
	}
	return themeInfo(saved, serverLayers, selected.ID)
}

// deleteTheme removes one of the session Profile's themes, clearing the
// selection when it named that theme.
func (h *Handler) deleteTheme(ctx context.Context, scope auth.Scope, req request) (bool, error) {
	themeID := trimmedVariable(req, "themeID")
	if err := h.store.DeleteTheme(ctx, scope.ProfileID, themeID); err != nil {
		return false, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityThemeDelete, "theme", themeID, ""); err != nil {
		return false, err
	}
	return true, nil
}

func (h *Handler) serverThemeInfo(ctx context.Context) (ServerThemeInfo, error) {
	layers, def, accent, err := h.serverThemeLayers(ctx)
	if err != nil {
		return ServerThemeInfo{}, err
	}
	result, err := resolveThemeLayers(layers)
	if err != nil {
		return ServerThemeInfo{}, err
	}
	info := ServerThemeInfo{Document: def.Document, AccentColor: accent, Repairs: themeRepairInfos(result.Repairs)}
	if !def.UpdatedAt.IsZero() {
		info.UpdatedAt = def.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return info, nil
}

// serverDefaultTheme reads the server-default layer. Every session may read
// it: it is what a Profile without a theme of its own resolves to.
func (h *Handler) serverDefaultTheme(ctx context.Context, _ auth.Scope) (ServerThemeInfo, error) {
	return h.serverThemeInfo(ctx)
}

// setServerDefaultTheme stores (or, with an empty document, clears) the
// owner's server default theme. A Console operation behind the Admin Session.
func (h *Handler) setServerDefaultTheme(ctx context.Context, _ auth.Scope, req request) (ServerThemeInfo, error) {
	if _, err := h.store.SetServerDefaultTheme(ctx, stringVar(req, "document"), time.Now().UTC()); err != nil {
		return ServerThemeInfo{}, err
	}
	return h.serverThemeInfo(ctx)
}

// resolvedTheme resolves the session Profile's theme: the server-default
// layer, then its selected theme when it has one.
func (h *Handler) resolvedTheme(ctx context.Context, scope auth.Scope) (ResolvedThemeInfo, error) {
	layers, _, _, err := h.serverThemeLayers(ctx)
	if err != nil {
		return ResolvedThemeInfo{}, err
	}
	selected, ok, err := h.store.SelectedTheme(ctx, scope.ProfileID)
	if err != nil {
		return ResolvedThemeInfo{}, err
	}
	info := ResolvedThemeInfo{}
	if ok {
		info.ThemeID = selected.ID
		layers = append(layers, selected.Document)
	}
	result, err := resolveThemeLayers(layers)
	if err != nil {
		return ResolvedThemeInfo{}, err
	}
	resolution, err := json.Marshal(result)
	if err != nil {
		return ResolvedThemeInfo{}, err
	}
	info.Layers = append([]string{}, layers...)
	info.Resolution = string(resolution)
	return info, nil
}
