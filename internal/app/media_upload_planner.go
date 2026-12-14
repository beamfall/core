package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/plugin"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/server"
	"github.com/beamfall/core/internal/store"
)

const (
	mediaUploadTargetLimit = 20
	// mediaUploadMemberLimit bounds how many of an Entity's Media are read to
	// find the folder its files live in.
	mediaUploadMemberLimit = 50
)

var (
	fallbackVideoExts = map[string]bool{
		".mkv":  true,
		".mp4":  true,
		".m4v":  true,
		".mov":  true,
		".avi":  true,
		".webm": true,
		".ts":   true,
	}
	fallbackEpisodicPattern = regexp.MustCompile(`(?i)^(.+?)[.\s_-]+(?:s(\d{1,2})e(\d{1,3})|(\d{1,2})x(\d{2,3}))(?:[.\s_-]|$)`)
	fallbackTitleYearParen  = regexp.MustCompile(`^(.+?)\s*\(((?:19|20)\d{2})\)\s*$`)
	fallbackTitleYearDot    = regexp.MustCompile(`(?i)^(.+?)[.\s_-]+((?:19|20)\d{2})(?:[.\s_-]+(?:2160p|1080p|720p|480p|4k|uhd|hdr|bluray|bdrip|web|webrip|h264|h265|x264|x265|hevc)|[.\s_-]|$)`)
	trailingSeqSegmentRe    = regexp.MustCompile(`^([A-Za-z]+)\s+0*(\d+)$`)
)

// mediaUploadPlanner proposes where uploaded files go. It reads each
// upload's name with the library plugin's filename parser, matches an Entity
// by the parsed title, and picks the folder that Entity's files already live
// in, so a later scan finds the file where it lands. Core never names a
// domain: labels come from the plugin bundle.
type mediaUploadPlanner struct {
	st      *store.Store
	parsers map[string]scanpkg.FilenameParser
	plugins *plugin.Registry
	enqueue func(ctx context.Context, job store.Job) (store.Job, error)
	now     func() time.Time
}

var _ server.MediaUploadPlanner = (*mediaUploadPlanner)(nil)

func newMediaUploadPlanner(st *store.Store, parsers map[string]scanpkg.FilenameParser, plugins *plugin.Registry, wake *jobWake) *mediaUploadPlanner {
	return &mediaUploadPlanner{
		st:      st,
		parsers: parsers,
		plugins: plugins,
		enqueue: func(ctx context.Context, job store.Job) (store.Job, error) {
			return enqueueAndWake(ctx, st, wake, job)
		},
		now: func() time.Time { return time.Now().UTC() },
	}
}

// mediaUploadLibrary is one Library's plugin and canonical first root.
type mediaUploadLibrary struct {
	filter   store.LibraryFilter
	pluginID string
	parser   scanpkg.FilenameParser
	root     string
	roots    []string
}

func (p *mediaUploadPlanner) library(ctx context.Context, filter store.LibraryFilter, libraryID store.LibraryID) (mediaUploadLibrary, error) {
	libraries, err := p.st.Libraries(ctx, filter)
	if err != nil {
		return mediaUploadLibrary{}, err
	}
	out := mediaUploadLibrary{filter: filter}
	found := false
	for _, library := range libraries {
		if library.ID == libraryID {
			found = true
			if library.PluginID != nil {
				out.pluginID = *library.PluginID
			}
		}
	}
	if !found {
		return mediaUploadLibrary{}, store.ValidationError("library not found")
	}
	out.filter.AllLibraries = false
	out.filter.AllowedIDs = []store.LibraryID{libraryID}
	out.parser = p.parsers[out.pluginID]
	roots, err := p.st.LibraryRoots(ctx, libraryID)
	if err != nil {
		return mediaUploadLibrary{}, err
	}
	for _, root := range roots {
		if canonical, err := filepath.EvalSymlinks(root); err == nil {
			out.roots = append(out.roots, canonical)
		}
	}
	if len(out.roots) == 0 {
		return mediaUploadLibrary{}, store.ValidationError("library has no reachable root")
	}
	out.root = out.roots[0]
	return out, nil
}

func (l mediaUploadLibrary) parse(path string) *server.MediaUploadParse {
	if l.parser != nil {
		parsed, ok := l.parser.Parse(path, scanpkg.ParseProbe{})
		if ok && strings.TrimSpace(parsed.Title) != "" {
			return &server.MediaUploadParse{
				Title:    parsed.Title,
				Year:     parsed.Year,
				Sequence: parsed.Sequence,
				Index:    parsed.Index,
				IndexEnd: parsed.IndexEnd,
			}
		}
	}
	return nil
}

func (l mediaUploadLibrary) parseWithFallback(relativeDir, fileName string) *server.MediaUploadParse {
	if parsed := l.parse(filepath.Join(l.root, filepath.FromSlash(relativeDir), fileName)); parsed != nil {
		return parsed
	}
	return parseFallbackUpload(relativeDir, fileName)
}

func parseFallbackUpload(relativeDir, fileName string) *server.MediaUploadParse {
	ext := strings.ToLower(filepath.Ext(fileName))
	if !fallbackVideoExts[ext] {
		return nil
	}
	stem := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	if m := fallbackEpisodicPattern.FindStringSubmatch(stem); m != nil {
		title := cleanParsedTitle(m[1])
		seqRaw, idxRaw := m[2], m[3]
		if seqRaw == "" {
			seqRaw, idxRaw = m[4], m[5]
		}
		if title == "" && relativeDir != "" {
			title = titleFromRelativeDir(relativeDir)
		}
		if title != "" {
			title, year := splitTrailingYear(title)
			seqNum, _ := strconv.Atoi(seqRaw)
			idxNum, _ := strconv.Atoi(idxRaw)
			seq := seqRaw
			if seqNum > 0 || seqRaw == "0" || seqRaw == "00" {
				seq = strconv.Itoa(seqNum)
			}
			return &server.MediaUploadParse{
				Title:    title,
				Year:     year,
				Sequence: seq,
				Index:    idxNum,
			}
		}
	}
	if m := fallbackTitleYearParen.FindStringSubmatch(stem); m != nil {
		if title := cleanParsedTitle(m[1]); title != "" {
			year, _ := strconv.Atoi(m[2])
			return &server.MediaUploadParse{Title: title, Year: year}
		}
	}
	if m := fallbackTitleYearDot.FindStringSubmatch(stem); m != nil {
		if title := cleanParsedTitle(m[1]); title != "" {
			year, _ := strconv.Atoi(m[2])
			return &server.MediaUploadParse{Title: title, Year: year}
		}
	}
	return nil
}

func cleanParsedTitle(raw string) string {
	replacer := strings.NewReplacer(".", " ", "_", " ")
	fields := strings.Fields(replacer.Replace(strings.TrimSpace(raw)))
	return strings.Trim(strings.Join(fields, " "), "- ")
}

func splitTrailingYear(title string) (string, int) {
	if m := fallbackTitleYearParen.FindStringSubmatch(title); m != nil {
		y, _ := strconv.Atoi(m[2])
		return strings.TrimSpace(m[1]), y
	}
	return title, 0
}

func titleFromRelativeDir(relDir string) string {
	parts := strings.Split(filepath.ToSlash(relDir), "/")
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" || trailingSeqSegmentRe.MatchString(trimmed) {
			continue
		}
		return cleanParsedTitle(trimmed)
	}
	return ""
}

// within reports whether a canonical root holds path.
func (l mediaUploadLibrary) within(path string) bool {
	for _, root := range l.roots {
		if underDir(path, root) {
			return true
		}
	}
	return false
}

func (l mediaUploadLibrary) isRoot(path string) bool {
	for _, root := range l.roots {
		if path == root {
			return true
		}
	}
	return false
}

func (l mediaUploadLibrary) resolveTargetBase(targetFolder string) (string, error) {
	trimmed := strings.TrimSpace(targetFolder)
	if trimmed == "" {
		return l.root, nil
	}
	if !filepath.IsAbs(trimmed) {
		return "", store.ValidationError("target folder must be absolute")
	}
	clean := filepath.Clean(trimmed)
	if canonical, err := filepath.EvalSymlinks(clean); err == nil {
		clean = canonical
	}
	if !l.within(clean) {
		return "", store.ValidationError("target folder is outside the library roots")
	}
	if strings.Contains(filepath.ToSlash(clean), "/.beamfall-trash") {
		return "", store.ValidationError("managed trash internals cannot be targeted")
	}
	return clean, nil
}

func cleanPlanRelativeDir(dir string) (string, error) {
	dir = strings.Trim(strings.ReplaceAll(strings.TrimSpace(dir), `\`, "/"), "/")
	if dir == "" {
		return "", nil
	}
	parts := strings.Split(dir, "/")
	if len(parts) > 16 {
		return "", store.ValidationError("relative folder is too deep")
	}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".beamfall-trash") || strings.ContainsRune(part, 0) {
			return "", store.ValidationError("relative folder must be safe path segments")
		}
	}
	return strings.Join(parts, "/"), nil
}

func (p *mediaUploadPlanner) PlanMediaUploads(
	ctx context.Context,
	filter store.LibraryFilter,
	libraryID store.LibraryID,
	targetFolder string,
	mode string,
	items []server.MediaUploadPlanInput,
) ([]server.MediaUploadPlan, error) {
	library, err := p.library(ctx, filter, libraryID)
	if err != nil {
		return nil, err
	}
	baseRoot, err := library.resolveTargetBase(targetFolder)
	if err != nil {
		return nil, err
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "", "auto", "folder":
	default:
		return nil, store.ValidationError("unknown upload placement mode")
	}
	seqLabel := p.sequenceLabel(library.pluginID)
	plannedFiles := map[string]bool{}
	out := make([]server.MediaUploadPlan, 0, len(items))
	for _, item := range items {
		fileName := strings.TrimSpace(item.FileName)
		if fileName == "" || strings.ContainsAny(fileName, `/\`) || fileName == "." || fileName == ".." {
			return nil, store.ValidationError("fileName must be a safe path segment")
		}
		relDir, relErr := cleanPlanRelativeDir(item.RelativeDir)
		if relErr != nil {
			return nil, relErr
		}
		plan := server.MediaUploadPlan{
			ClientID:    item.ClientID,
			FileName:    fileName,
			RelativeDir: relDir,
		}
		if mode != "folder" {
			plan.Parsed = library.parseWithFallback(relDir, fileName)
			if plan.Parsed != nil {
				target, matchErr := p.matchTarget(ctx, library, plan.Parsed)
				if matchErr != nil {
					return nil, matchErr
				}
				plan.Target = target
			}
		}
		plan.Destination, plan.PlacementKind = proposeMediaUploadDestinationWithKind(
			baseRoot, relDir, seqLabel, plan.Parsed, plan.Target, mode,
		)
		fullTarget := filepath.Join(plan.Destination, fileName)
		if plannedFiles[fullTarget] {
			plan.Conflict = true
		} else if _, statErr := os.Lstat(fullTarget); statErr == nil {
			plan.Conflict = true
		}
		plannedFiles[fullTarget] = true
		out = append(out, plan)
	}
	return out, nil
}

func (p *mediaUploadPlanner) ProposeMediaUploads(ctx context.Context, filter store.LibraryFilter, libraryID store.LibraryID, uploads []store.MediaUpload) ([]server.MediaUploadProposal, error) {
	library, err := p.library(ctx, filter, libraryID)
	if err != nil {
		return nil, err
	}
	seqLabel := p.sequenceLabel(library.pluginID)
	out := make([]server.MediaUploadProposal, 0, len(uploads))
	for _, upload := range uploads {
		proposal := server.MediaUploadProposal{UploadID: upload.ID, FileName: upload.FileName}
		proposal.Parsed = library.parseWithFallback(upload.RelativeDir, upload.FileName)
		if proposal.Parsed != nil {
			target, err := p.matchTarget(ctx, library, proposal.Parsed)
			if err != nil {
				return nil, err
			}
			proposal.Target = target
		}
		proposal.Destination, _ = proposeMediaUploadDestinationWithKind(
			library.root, upload.RelativeDir, seqLabel, proposal.Parsed, proposal.Target, "",
		)
		proposal.Rescan = library.parse(filepath.Join(proposal.Destination, upload.FileName))
		if _, err := os.Lstat(filepath.Join(proposal.Destination, upload.FileName)); err == nil {
			proposal.Conflict = true
		}
		out = append(out, proposal)
	}
	return out, nil
}

func proposeMediaUploadDestination(root, relativeDir string, parsed *server.MediaUploadParse, target *server.MediaUploadTarget) string {
	dest, _ := proposeMediaUploadDestinationWithKind(root, relativeDir, "", parsed, target, "")
	return dest
}

func proposeMediaUploadDestinationWithKind(
	root, relativeDir, seqLabel string,
	parsed *server.MediaUploadParse,
	target *server.MediaUploadTarget,
	mode string,
) (string, string) {
	if mode == "folder" {
		if relativeDir != "" {
			return filepath.Join(root, filepath.FromSlash(relativeDir)), "folder"
		}
		return root, "folder"
	}
	switch {
	case target != nil && target.Destination != "":
		dest := target.Destination
		if parsed != nil && parsed.Sequence != "" {
			if seqSeg := sequenceFolderSegment(seqLabel, parsed.Sequence, relativeDir); seqSeg != "" && !folderAlreadyMatchesSequence(dest, parsed.Sequence) {
				if sub := filepath.Join(dest, seqSeg); sub != "" {
					dest = sub
				}
			}
		}
		return dest, "matched"
	case parsed != nil && parsed.Sequence != "":
		titleDir := mediaUploadFolderName(parsed.Title)
		if parsed.Year > 0 && titleDir != "" {
			titleDir += " (" + strconv.Itoa(parsed.Year) + ")"
		}
		seqDir := sequenceFolderSegment(seqLabel, parsed.Sequence, relativeDir)
		if titleDir != "" && seqDir != "" {
			return filepath.Join(root, titleDir, seqDir), "sequence"
		}
		if titleDir != "" {
			return filepath.Join(root, titleDir), "sequence"
		}
	case relativeDir != "":
		return filepath.Join(root, filepath.FromSlash(relativeDir)), "folder"
	case parsed != nil:
		name := mediaUploadFolderName(parsed.Title)
		if parsed.Year > 0 {
			name += " (" + strconv.Itoa(parsed.Year) + ")"
		}
		if name != "" {
			return filepath.Join(root, name), "title-year"
		}
	}
	return root, "folder"
}

func folderAlreadyMatchesSequence(dest, seq string) bool {
	base := strings.TrimSpace(filepath.Base(dest))
	if m := trailingSeqSegmentRe.FindStringSubmatch(base); m != nil {
		if want, err := strconv.Atoi(seq); err == nil {
			if got, err2 := strconv.Atoi(m[2]); err2 == nil {
				return want == got
			}
		}
	}
	return false
}

func sequenceFolderSegment(seqLabel, seq, relativeDir string) string {
	seq = strings.TrimSpace(seq)
	if seq == "" {
		return ""
	}
	prefix := strings.TrimSpace(seqLabel)
	if prefix == "" && relativeDir != "" {
		parts := strings.Split(filepath.ToSlash(relativeDir), "/")
		for i := len(parts) - 1; i >= 0; i-- {
			if m := trailingSeqSegmentRe.FindStringSubmatch(strings.TrimSpace(parts[i])); m != nil {
				prefix = m[1]
				break
			}
		}
	}
	if prefix == "" {
		prefix = "Series"
	}
	if num, err := strconv.Atoi(seq); err == nil && num >= 0 {
		return fmt.Sprintf("%s %02d", prefix, num)
	}
	return mediaUploadFolderName(prefix + " " + seq)
}

func (p *mediaUploadPlanner) sequenceLabel(pluginID string) string {
	bundle, ok := activeBundle(p.plugins, pluginID)
	if !ok {
		return ""
	}
	for _, kind := range bundle.EntityKinds {
		if kind.Archetype != "container" {
			continue
		}
		for _, rel := range kind.Relations {
			if rel.ToKind != "" && rel.ToKind != kind.Name {
				if label := strings.TrimSpace(kind.DisplayName.Resolve("")); label != "" {
					return label
				}
			}
		}
	}
	return ""
}

// mediaUploadFolderName makes a title safe as one path segment.
func mediaUploadFolderName(title string) string {
	title = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', 0:
			return '-'
		}
		return r
	}, strings.TrimSpace(title))
	title = strings.Trim(title, ". ")
	return title
}

// matchTarget picks the Entity whose title matches the parse, preferring an
// equal year, and resolves the folder for the parsed sequence.
func (p *mediaUploadPlanner) matchTarget(ctx context.Context, library mediaUploadLibrary, parsed *server.MediaUploadParse) (*server.MediaUploadTarget, error) {
	items, err := p.st.SearchEntities(ctx, library.filter, parsed.Title, mediaUploadTargetLimit)
	if err != nil {
		return nil, err
	}
	var best *store.SourceItem
	for i := range items {
		item := &items[i]
		if !strings.EqualFold(strings.TrimSpace(item.Title), strings.TrimSpace(parsed.Title)) {
			continue
		}
		if parsed.Year > 0 && item.Year == parsed.Year {
			best = item
			break
		}
		if best == nil {
			best = item
		}
	}
	if best == nil {
		return nil, nil
	}
	target, err := p.target(ctx, library, *best, parsed.Sequence)
	if err != nil {
		return nil, err
	}
	return &target, nil
}

func (p *mediaUploadPlanner) target(ctx context.Context, library mediaUploadLibrary, item store.SourceItem, sequence string) (server.MediaUploadTarget, error) {
	destination, err := p.entityFolder(ctx, library, store.EntityID(item.ID), sequence)
	if err != nil {
		return server.MediaUploadTarget{}, err
	}
	// Search rows carry the generic "entity" kind; the label needs the
	// Entity's own kind.
	kind := item.Kind
	if entity, err := p.st.Entity(ctx, store.EntityID(item.ID), library.filter); err == nil {
		kind = entity.Kind
	}
	return server.MediaUploadTarget{
		EntityID:    string(item.ID),
		Title:       item.Title,
		Year:        item.Year,
		KindLabel:   p.kindLabel(library.pluginID, kind),
		Destination: destination,
	}, nil
}

// entityFolder returns the folder of the Entity's files whose parse carries
// the same sequence, else the files' common folder, else "".
func (p *mediaUploadPlanner) entityFolder(ctx context.Context, library mediaUploadLibrary, entityID store.EntityID, sequence string) (string, error) {
	members, err := p.st.MediaForEntity(ctx, entityID, library.filter)
	if err != nil {
		return "", err
	}
	if len(members) > mediaUploadMemberLimit {
		members = members[:mediaUploadMemberLimit]
	}
	var dirs []string
	for _, member := range members {
		files, err := p.st.MediaFilesForMedia(ctx, member.ID, library.filter)
		if err != nil {
			continue
		}
		for _, file := range files {
			if !library.within(filepath.Clean(file.Path)) {
				continue
			}
			dir := filepath.Dir(filepath.Clean(file.Path))
			if sequence != "" {
				if parsed := library.parse(file.Path); parsed != nil && parsed.Sequence == sequence {
					return dir, nil
				}
			}
			dirs = append(dirs, dir)
		}
	}
	if len(dirs) == 0 {
		return "", nil
	}
	common := commonMediaUploadDir(dirs)
	if parent := filepath.Dir(common); sequence != "" && allSame(dirs) && library.within(parent) && !library.isRoot(parent) {
		// Every file shares one folder below the Entity's own folder and none
		// has this sequence: the new sequence belongs beside that folder.
		common = parent
	}
	if !library.within(common) {
		return "", nil
	}
	return common, nil
}

func allSame(dirs []string) bool {
	for _, dir := range dirs[1:] {
		if dir != dirs[0] {
			return false
		}
	}
	return true
}

// underDir reports whether path is dir or lies beneath it. A filesystem or
// drive root ("/" or `D:\`) already ends in a separator, which is not doubled.
func underDir(path, dir string) bool {
	sep := string(filepath.Separator)
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, sep)+sep)
}

func commonMediaUploadDir(dirs []string) string {
	if len(dirs) == 0 {
		return ""
	}
	common := dirs[0]
	for _, dir := range dirs[1:] {
		for !underDir(dir, common) {
			parent := filepath.Dir(common)
			if parent == common {
				return ""
			}
			common = parent
		}
	}
	return common
}

func (p *mediaUploadPlanner) kindLabel(pluginID, kind string) string {
	if bundle, ok := activeBundle(p.plugins, pluginID); ok {
		for _, entityKind := range bundle.EntityKinds {
			if entityKind.Name == kind {
				if label := strings.TrimSpace(entityKind.DisplayName.Resolve("")); label != "" {
					return label
				}
			}
		}
	}
	return kind
}

func (p *mediaUploadPlanner) SearchMediaUploadTargets(ctx context.Context, filter store.LibraryFilter, libraryID store.LibraryID, query string) ([]server.MediaUploadTarget, error) {
	library, err := p.library(ctx, filter, libraryID)
	if err != nil {
		return nil, err
	}
	items, err := p.st.SearchEntities(ctx, library.filter, query, mediaUploadTargetLimit)
	if err != nil {
		return nil, err
	}
	out := make([]server.MediaUploadTarget, 0, len(items))
	for _, item := range items {
		target, err := p.target(ctx, library, item, "")
		if err != nil {
			return nil, err
		}
		if target.Destination == "" {
			name := mediaUploadFolderName(item.Title)
			if item.Year > 0 {
				name += " (" + strconv.Itoa(item.Year) + ")"
			}
			target.Destination = library.root
			if name != "" {
				target.Destination = filepath.Join(library.root, name)
			}
		}
		out = append(out, target)
	}
	return out, nil
}

func (p *mediaUploadPlanner) MediaUploadCommitted(ctx context.Context, libraryID store.LibraryID, root string) error {
	job, err := newScanJob(libraryID, root, p.now())
	if err != nil {
		return err
	}
	active, err := p.enqueue(ctx, job)
	if err != nil || active.Status == store.JobStatusQueued {
		return err
	}
	// The scan already under way may have passed the new file's folder, so
	// queue one follow-up behind it; later uploads during the same scan
	// dedupe into that follow-up.
	job.DedupeKey += ":after:" + string(active.ID)
	job.ID = ""
	_, err = p.enqueue(ctx, job)
	return err
}
