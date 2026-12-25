package scan

import (
	"sync"

	"github.com/beamfall/core/internal/store"
	sdk "github.com/beamfall/plugin-sdk"
)

// DynamicParserLookup resolves a library-scoped FilenameParser at scan time,
// allowing hot-reloaded plugins (such as WASM parsers) to take effect without
// boot-time snapshotting.
type DynamicParserLookup func(pluginID string, libraryID store.LibraryID) (FilenameParser, bool)

var (
	dynamicParserLookupMu sync.RWMutex
	dynamicParserLookup   DynamicParserLookup
)

// SetDynamicParserLookup installs (or clears, when nil) the dynamic
// library-scoped parser resolver consulted at the start of every Library scan.
func SetDynamicParserLookup(fn func(pluginID string, libraryID store.LibraryID) (FilenameParser, bool)) {
	dynamicParserLookupMu.Lock()
	defer dynamicParserLookupMu.Unlock()
	dynamicParserLookup = fn
}

func currentDynamicParserLookup() DynamicParserLookup {
	dynamicParserLookupMu.RLock()
	defer dynamicParserLookupMu.RUnlock()
	return dynamicParserLookup
}

func resolveScanParser(parsers map[string]FilenameParser, pluginID string, libraryID store.LibraryID) FilenameParser {
	if fn := currentDynamicParserLookup(); fn != nil {
		if p, ok := fn(pluginID, libraryID); ok && p != nil {
			return p
		}
	}
	return parsers[pluginID]
}

// Type aliases: scan types now live in the plugin SDK so first-party plugin
// modules can implement the parser seams without importing internal/scan.

type ParsedMedia = sdk.ParsedMedia
type ParsedTextField = sdk.ParsedTextField
type ParsedField = sdk.ParsedField
type ParseProbe = sdk.ParseProbe
type ParseContext = sdk.ParseContext
type DirectoryMediaFileCount = sdk.DirectoryMediaFileCount
type FilenameParser = sdk.FilenameParser
type ContextFilenameParser = sdk.ContextFilenameParser
type MediaFieldParser = sdk.MediaFieldParser
type TypedMediaFieldParser = sdk.TypedMediaFieldParser

// folderPosterParser opts into using the media group's folder and its first
// Part for poster discovery.
type folderPosterParser interface {
	UseFolderPoster()
}

// embeddedTagParser marks a parser that reads the title or year from the
// file's embedded tags itself. An unchanged, never-identified file is probed
// before its auto-identify retry, so the search uses the tags rather than a
// filename that may contradict them (CORE-3026). Other parsers are probed
// only for a bundle's embedded tag hints, which keeps rescans of large
// unidentified libraries from re-probing every file.
type embeddedTagParser interface {
	ReadsEmbeddedTags()
}

const (
	DirectoryMediaFileCountUnknown  = sdk.DirectoryMediaFileCountUnknown
	DirectoryMediaFileCountSingle   = sdk.DirectoryMediaFileCountSingle
	DirectoryMediaFileCountMultiple = sdk.DirectoryMediaFileCountMultiple
)

// MediaTitler is an optional extension of FilenameParser for parsers whose
// parsed title names a container rather than the file (several files share
// it). A non-empty MediaTitle becomes the imported Media's title; the parsed
// title still drives identification. Parsers that do not implement it, or
// return "", keep the parsed title.
type MediaTitler interface {
	MediaTitle(path string, probe ParseProbe) string
}

// IdentifiedMediaTitler is an optional extension of MediaTitler for parsers
// whose per-file title can name what identification found ("S03E01 · Smells
// Like Mean Spirit"). fields are the identification's plugin-declared Media
// field values by bare name, as text. A "" result keeps the MediaTitle rule.
type IdentifiedMediaTitler interface {
	IdentifiedMediaTitle(path string, probe ParseProbe, fields map[string]string) string
}

// PartMarkerTitler is an optional extension of FilenameParser for parsers that
// group several files into one Media's ordered Parts. It supplies the
// human-facing navigation Marker title for one Part without adding domain
// vocabulary to Core. Parsers that do not implement it fall back to the file
// title.
type PartMarkerTitler interface {
	PartMarkerTitle(path string, probe ParseProbe) string
}

// ContextRefusalReasoner is an optional extension of ContextFilenameParser
// returning the human-readable reason one file in a multi-file folder was refused.
type ContextRefusalReasoner interface {
	ContextRefusalReason(path string, probe ParseProbe, context ParseContext) string
}

// DirectoryFilenameParser is an optional extension of FilenameParser that
// resolves all non-image media files in a flat directory together. Returning
// handled=false delegates back to per-file parsing.
type DirectoryFilenameParser interface {
	ParseDirectory(dir string, probes map[string]ParseProbe, hasMediaSubdirs bool) (parsed map[string]ParsedMedia, refusalReason string, handled bool)
}
