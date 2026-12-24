package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"

	sdk "github.com/beamfall/plugin-sdk"
)

// FileManagementPlugin is what a Library's owning plugin contributes to file
// management. The zero value uses Core base defaults.
type FileManagementPlugin struct {
	Spec *sdk.FileManagementSpec
	// InteractiveSidecars are Bundle.InteractiveSidecars extensions (lowercase,
	// no leading dot).
	InteractiveSidecars []string
	// ParsePath reads a file path as a scan of a Library with this family scope
	// would. Nil when the plugin has no parser that can run under the store lock.
	ParsePath func(path, familyScope string) (sdk.ParsedMedia, bool)
	// OwnsFolderFiles reports whether an item with these fields is what the
	// fixed-name files beside it describe. Where it is not, they describe a
	// container and stay when the item leaves. Nil means every item does.
	OwnsFolderFiles func(fields map[string]string) bool
}

// FileManagementResolver looks up a plugin by its canonical ID, "" for a
// Library bound to none. It runs with the store lock held, often inside a write
// transaction, so it MUST NOT call the Store: a nested read lock deadlocks
// against a waiting writer.
type FileManagementResolver func(pluginID string) FileManagementPlugin

// SetFileManagementResolver registers the composition root's plugin lookup.
// Nil uses Core base defaults for every Library.
func (s *Store) SetFileManagementResolver(fn FileManagementResolver) {
	if fn == nil {
		s.fileMgmtResolver.Store(nil)
		return
	}
	s.fileMgmtResolver.Store(&fn)
}

// libraryFileManagementLocked returns what libraryID's plugin contributes and
// the Library's family scope, read through the caller's reader or transaction.
func (s *Store) libraryFileManagementLocked(ctx context.Context, q queryRower, libraryID LibraryID) (FileManagementPlugin, string, error) {
	resolve := s.fileMgmtResolver.Load()
	if resolve == nil || libraryID == "" {
		return FileManagementPlugin{}, "", nil
	}
	var pluginID, familyScope sql.NullString
	err := q.QueryRowContext(ctx, "SELECT plugin_id, family_scope FROM library WHERE id = ?", libraryID).Scan(&pluginID, &familyScope)
	if errors.Is(err, sql.ErrNoRows) {
		return FileManagementPlugin{}, "", nil
	}
	if err != nil {
		return FileManagementPlugin{}, "", err
	}
	return (*resolve)(CanonicalPluginID(pluginID.String)), familyScope.String, nil
}

// resolveLibraryFileSpecLocked fills in whichever of spec and interactive the
// caller did not supply from the Library's plugin.
func (s *Store) resolveLibraryFileSpecLocked(ctx context.Context, q queryRower, libraryID LibraryID, spec *sdk.FileManagementSpec, interactive []string) (*sdk.FileManagementSpec, []string, error) {
	if spec != nil && len(interactive) > 0 {
		return spec, interactive, nil
	}
	owner, _, err := s.libraryFileManagementLocked(ctx, q, libraryID)
	if err != nil {
		return nil, nil, err
	}
	if spec == nil {
		spec = owner.Spec
	}
	if len(interactive) == 0 {
		interactive = owner.InteractiveSidecars
	}
	return spec, interactive, nil
}

// FileUnitCompanion describes one companion sidecar file coupled to a primary
// media file on disk (ADR-0258).
type FileUnitCompanion struct {
	Path            string `json:"path"`
	RelPath         string `json:"relPath"`
	Kind            string `json:"kind"`
	MatchMode       string `json:"matchMode"`
	RenameWithMedia bool   `json:"renameWithMedia"`
	RewritePaths    bool   `json:"rewritePaths,omitempty"`
	SizeBytes       int64  `json:"sizeBytes,omitempty"`
	// StemSuffix is the trailing part of RelPath after the primary media's stem
	// (e.g. ".en.forced.srt" or "-poster.jpg") when RenameWithMedia is true.
	StemSuffix string `json:"stemSuffix,omitempty"`
}

// FileUnit is the resolved set of companion sidecars and effective folder-unit
// mode for one primary media file.
type FileUnit struct {
	PrimaryPath        string              `json:"primaryPath"`
	Dir                string              `json:"dir"`
	FolderUnitMode     string              `json:"folderUnitMode"`
	FolderUnitDegraded bool                `json:"folderUnitDegraded,omitempty"`
	FolderUnitDir      string              `json:"folderUnitDir,omitempty"`
	Companions         []FileUnitCompanion `json:"companions"`

	// folderFiles are the fixed-name files that describe the item's container.
	folderFiles []string
}

var coreBaseCaptionExts = []string{".srt", ".vtt", ".ass"}

// ResolveFileUnit resolves all companion sidecars and the effective
// FolderUnitMode for mediaPath using os.Root (openManagedDir). Symlinks,
// non-regular files, .beamfall-trash, and other cataloged media_file rows are
// skipped.
func (s *Store) ResolveFileUnit(
	ctx context.Context,
	libraryID LibraryID,
	mediaPath string,
	spec *sdk.FileManagementSpec,
	interactiveSidecars ...string,
) (FileUnit, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return FileUnit{}, err
	}
	if libraryID != "" {
		if err := s.rejectEncryptedFileManagementTx(ctx, s.catalogR, libraryID); err != nil {
			return FileUnit{}, err
		}
	}
	return s.resolveFileUnitLocked(ctx, s.catalogR, libraryID, mediaPath, spec, interactiveSidecars)
}

// ResolveFileUnits resolves each of mediaPaths as ResolveFileUnit does with the
// Library's own rules, keyed by the path as given, and lists each folder once
// for all of them. A path that does not resolve is left out.
func (s *Store) ResolveFileUnits(ctx context.Context, libraryID LibraryID, mediaPaths []string) (map[string]FileUnit, error) {
	units := make(map[string]FileUnit, len(mediaPaths))
	if len(mediaPaths) == 0 {
		return units, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if libraryID != "" {
		if err := s.rejectEncryptedFileManagementTx(ctx, s.catalogR, libraryID); err != nil {
			return nil, err
		}
	}
	folders := s.newUnitFolders(s.catalogR, libraryID, nil, nil, false)
	if err := folders.prepare(ctx); err != nil {
		return nil, err
	}
	for _, path := range mediaPaths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if unit, err := folders.resolve(ctx, path); err == nil {
			units[path] = unit
		}
	}
	return units, nil
}

func (s *Store) resolveFileUnitLocked(
	ctx context.Context,
	q catalogQueryer,
	libraryID LibraryID,
	mediaPath string,
	spec *sdk.FileManagementSpec,
	interactiveSidecars []string,
) (FileUnit, error) {
	return s.newUnitFolders(q, libraryID, spec, interactiveSidecars, false).resolve(ctx, mediaPath)
}

// ownsFolderFilesLocked asks the Library's plugin whether the item at path is
// what the fixed-name files beside it describe. A file with no catalog row yet
// answers for what its path says it is.
func (s *Store) ownsFolderFilesLocked(ctx context.Context, q queryRower, libraryID LibraryID, path string, id MediaID) (bool, error) {
	owner, familyScope, err := s.libraryFileManagementLocked(ctx, q, libraryID)
	if err != nil || owner.OwnsFolderFiles == nil {
		return true, err
	}
	fields := map[string]string{}
	if id == "" {
		if owner.ParsePath != nil {
			if parsed, ok := owner.ParsePath(path, familyScope); ok {
				fields["class"] = parsed.Class
			}
		}
		return owner.OwnsFolderFiles(fields), nil
	}
	values, err := s.mediaFieldsSQL(ctx, id)
	if err != nil {
		return false, err
	}
	for _, f := range values {
		fields[f.Name] = fieldDisplayValue(f)
	}
	return owner.OwnsFolderFiles(fields), nil
}

func (u FileUnit) movableDirectory(root string) bool {
	return !u.FolderUnitDegraded && u.FolderUnitDir != "" && u.FolderUnitDir != root &&
		pathWithinRoot(root, u.FolderUnitDir)
}

type companionRule struct {
	kind            string
	matchMode       string
	suffixes        []string
	fixedNames      []string
	extensions      []string
	renameWithMedia bool
	rewritePaths    bool
}

func buildMergedCompanionRules(spec *sdk.FileManagementSpec, interactiveSidecars []string) []companionRule {
	rules := make([]companionRule, 0, 4)
	if spec != nil {
		for _, c := range spec.CompanionSidecars {
			exts := make([]string, 0, len(c.Extensions))
			for _, e := range c.Extensions {
				exts = append(exts, normalizeDotExt(e))
			}
			sfxs := make([]string, 0, len(c.Suffixes))
			for _, s := range c.Suffixes {
				sfxs = append(sfxs, strings.ToLower(s))
			}
			fixed := make([]string, 0, len(c.FixedNames))
			for _, f := range c.FixedNames {
				f = strings.ToLower(f)
				if filepath.Ext(f) != "" || len(exts) == 0 {
					fixed = append(fixed, f)
					continue
				}
				// A name without an extension stands for each declared one.
				for _, ext := range exts {
					fixed = append(fixed, f+ext)
				}
			}
			rules = append(rules, companionRule{
				kind:            c.Kind,
				matchMode:       c.MatchMode,
				suffixes:        sfxs,
				fixedNames:      fixed,
				extensions:      exts,
				renameWithMedia: c.RenameWithMedia,
				rewritePaths:    c.RewritePaths,
			})
		}
	}
	if len(interactiveSidecars) > 0 {
		exts := make([]string, 0, len(interactiveSidecars))
		for _, ext := range interactiveSidecars {
			if norm := normalizeDotExt(ext); norm != "" {
				exts = append(exts, norm)
			}
		}
		if len(exts) > 0 {
			rules = append(rules, companionRule{
				kind:            "interactive",
				matchMode:       "stem-dot",
				extensions:      exts,
				renameWithMedia: true,
			})
		}
	}
	// Core base captions (.srt, .vtt, .ass) always travel with their primary media.
	rules = append(rules, companionRule{
		kind:            "caption",
		matchMode:       "stem-dot",
		extensions:      coreBaseCaptionExts,
		renameWithMedia: true,
	})
	return rules
}

func normalizeDotExt(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext == "" {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		return "." + ext
	}
	return ext
}

func matchCompanionEntry(
	name, lowerBase, lowerStem string,
	stemLen int,
	rules []companionRule,
	allowFolderFixed bool,
) (FileUnitCompanion, bool) {
	name = norm.NFC.String(name)
	lowerName := strings.ToLower(name)
	if lowerName == lowerBase {
		return FileUnitCompanion{}, false
	}
	ext := filepath.Ext(lowerName)
	candidateStem := strings.TrimSuffix(lowerName, ext)

	for _, rule := range rules {
		switch rule.matchMode {
		case "stem-exact":
			if ext == "" || !slices.Contains(rule.extensions, ext) {
				continue
			}
			if candidateStem == lowerStem {
				return FileUnitCompanion{
					Kind:            rule.kind,
					MatchMode:       rule.matchMode,
					RenameWithMedia: rule.renameWithMedia,
					RewritePaths:    rule.rewritePaths,
					StemSuffix:      companionStemSuffix(name, stemLen, rule.renameWithMedia),
				}, true
			}
		case "stem-dot":
			if ext == "" || !slices.Contains(rule.extensions, ext) {
				continue
			}
			if candidateStem == lowerStem || strings.HasPrefix(candidateStem, lowerStem+".") {
				return FileUnitCompanion{
					Kind:            rule.kind,
					MatchMode:       rule.matchMode,
					RenameWithMedia: rule.renameWithMedia,
					RewritePaths:    rule.rewritePaths,
					StemSuffix:      companionStemSuffix(name, stemLen, rule.renameWithMedia),
				}, true
			}
		case "stem-suffix":
			if ext == "" || !slices.Contains(rule.extensions, ext) {
				continue
			}
			for _, sfx := range rule.suffixes {
				if candidateStem == lowerStem+sfx {
					return FileUnitCompanion{
						Kind:            rule.kind,
						MatchMode:       rule.matchMode,
						RenameWithMedia: rule.renameWithMedia,
						RewritePaths:    rule.rewritePaths,
						StemSuffix:      companionStemSuffix(name, stemLen, rule.renameWithMedia),
					}, true
				}
			}
		case "folder-fixed":
			if !allowFolderFixed {
				continue
			}
			if matchesFixedName(rule.fixedNames, lowerName) {
				return FileUnitCompanion{
					Kind:            rule.kind,
					MatchMode:       rule.matchMode,
					RenameWithMedia: false,
					RewritePaths:    rule.rewritePaths,
				}, true
			}
		}
	}
	return FileUnitCompanion{}, false
}

// matchesFixedName accepts an exact name, or a glob such as "*.opf" for files
// whose names a plugin cannot list.
func matchesFixedName(fixed []string, lowerName string) bool {
	return slices.ContainsFunc(fixed, func(pattern string) bool {
		if pattern == lowerName {
			return true
		}
		ok, err := filepath.Match(pattern, lowerName)
		return strings.Contains(pattern, "*") && err == nil && ok
	})
}

func companionStemSuffix(name string, stemRunes int, renameWithMedia bool) string {
	if !renameWithMedia || stemRunes <= 0 {
		return ""
	}
	runes := []rune(name)
	if len(runes) <= stemRunes {
		return ""
	}
	return string(runes[stemRunes:])
}

// targetPathForCompanion computes the destination path for a companion when its
// primary media file moves or renames to newMediaPath.
func targetPathForCompanion(c FileUnitCompanion, newMediaPath string) string {
	newDir := filepath.Dir(newMediaPath)
	if c.RenameWithMedia && c.StemSuffix != "" {
		newBase := filepath.Base(newMediaPath)
		newStem := strings.TrimSuffix(newBase, filepath.Ext(newBase))
		return filepath.Join(newDir, newStem+c.StemSuffix)
	}
	return filepath.Join(newDir, c.RelPath)
}

type companionMovePlan struct {
	oldPath string
	newPath string
	oldRel  string
	newRel  string
	move    managedMove
	// rewrite marks a companion that names the media file inside itself.
	rewrite bool
	// info is the file the plan listed; apply moves no other.
	info os.FileInfo
}

func (s *Store) planCompanionMoves(unit FileUnit, newMediaPath, destRoot string) ([]companionMovePlan, error) {
	if len(unit.Companions) == 0 {
		return nil, nil
	}
	plans := make([]companionMovePlan, 0, len(unit.Companions))
	for _, c := range unit.Companions {
		dst := targetPathForCompanion(c, newMediaPath)
		if dst == c.Path {
			continue
		}
		if destRoot != "" {
			if err := validateManagedTarget(destRoot, dst); err != nil {
				return nil, err
			}
		}
		mv, err := s.prepareManagedMove(c.Path, dst)
		if err != nil {
			return nil, err
		}
		plans = append(plans, companionMovePlan{
			oldPath: c.Path,
			newPath: dst,
			oldRel:  filepath.Base(c.Path),
			newRel:  filepath.Base(dst),
			move:    mv,
		})
	}
	return plans, nil
}

// updateSidecarCaptionRelPathsTx updates media_file_sidecar_caption.rel_path
// inside tx for any sidecar captions whose basename changed during a rename,
// move, or organize of the media file at mediaPath (post-update path in media_file).
func updateSidecarCaptionRelPathsTx(ctx context.Context, tx *sql.Tx, mediaPath string, renamed [][2]string) error {
	if len(renamed) == 0 {
		return nil
	}
	var fp string
	err := tx.QueryRowContext(ctx,
		`SELECT content_fingerprint FROM media_file WHERE path = ? AND missing_at_ms IS NULL`,
		mediaPath,
	).Scan(&fp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, pair := range renamed {
		oldRel, newRel := pair[0], pair[1]
		if oldRel == "" || newRel == "" || oldRel == newRel {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE media_file_sidecar_caption
			SET rel_path = ?
			WHERE content_fingerprint = ? AND rel_path = ?
		`, newRel, fp, oldRel); err != nil {
			return err
		}
	}
	return nil
}
