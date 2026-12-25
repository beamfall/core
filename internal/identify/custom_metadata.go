package identify

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"sort"
	"strings"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// DefaultCustomMetadataScraperID is the provenance scraper ID recorded when a
// custom metadata provider is invoked with an empty scraper ID.
const DefaultCustomMetadataScraperID = "wasm"

// ExternalMetadataCandidate is one search candidate returned by a
// CustomMetadataSource (such as a WASM metadata provider plugin).
type ExternalMetadataCandidate struct {
	ExternalID, Scheme, Title, Summary, ImageURL string
	Year                                         int
	Score                                        float64
	Fields                                       map[string]any
}

// ExternalMetadataDocument is one full metadata document returned by a
// CustomMetadataSource for a chosen candidate.
type ExternalMetadataDocument struct {
	ExternalID, Title, Summary, ImageURL string
	Year                                 int
	ExternalIDs                          map[string]string
	Fields                               []store.MediaField
	Tags                                 []string
}

// CustomMetadataSource is the consumer-side seam over dynamic metadata
// provider plugins (such as WASM plugins implementing MetadataSearch and
// MetadataFetch).
type CustomMetadataSource interface {
	HasMetadataProvider(pluginID string) bool
	SearchMetadata(ctx context.Context, libraryID store.LibraryID, pluginID, query string, year int, mediaClass string, externalIDs map[string]string) ([]ExternalMetadataCandidate, error)
	FetchMetadata(ctx context.Context, libraryID store.LibraryID, pluginID, externalID, scheme string, mediaID store.MediaID, locale string) (ExternalMetadataDocument, error)
}

type mediaLibraryReader interface {
	MediaLibrary(ctx context.Context, id store.MediaID) (store.LibraryID, error)
}

type externalIDWriter interface {
	AddMediaExternalID(ctx context.Context, mediaID store.MediaID, scheme, value string) error
}

// SetCustomMetadataSource wires (or clears) the dynamic metadata provider
// source. Safe for concurrent calls with Search, Lookup, Apply, and AutoIdentify.
func (s *Service) SetCustomMetadataSource(src CustomMetadataSource) {
	s.customMetaMu.Lock()
	defer s.customMetaMu.Unlock()
	s.customMeta = src
}

func (s *Service) customMetadataSource() CustomMetadataSource {
	s.customMetaMu.RLock()
	defer s.customMetaMu.RUnlock()
	return s.customMeta
}

// HasCustomMetadataProvider reports whether a dynamic custom metadata provider
// is currently available for pluginID.
func (s *Service) HasCustomMetadataProvider(pluginID string) bool {
	src := s.customMetadataSource()
	return src != nil && pluginID != "" && src.HasMetadataProvider(pluginID)
}

func (s *Service) customMetadataFor(pluginID, scraperID string) (CustomMetadataSource, bool) {
	if pluginID == "" {
		return nil, false
	}
	if scraperID != "" && scraperID != pluginID && scraperID != DefaultCustomMetadataScraperID {
		return nil, false
	}
	src := s.customMetadataSource()
	if src == nil || !src.HasMetadataProvider(pluginID) {
		return nil, false
	}
	return src, true
}

func (s *Service) usesCustomMetadata(pluginID, scraperID string) bool {
	_, ok := s.customMetadataFor(pluginID, scraperID)
	return ok
}

func effectiveCustomScraperID(scraperID string) string {
	if strings.TrimSpace(scraperID) == "" {
		return DefaultCustomMetadataScraperID
	}
	return scraperID
}

func (s *Service) mediaLibraryForID(ctx context.Context, mediaID store.MediaID) (store.LibraryID, error) {
	if mediaID == "" {
		return "", nil
	}
	if reader, ok := s.store.(mediaLibraryReader); ok {
		return reader.MediaLibrary(ctx, mediaID)
	}
	if s.entities != nil {
		return s.entities.MediaLibrary(ctx, mediaID)
	}
	return "", nil
}

func (s *Service) mediaExternalIDMap(ctx context.Context, mediaID store.MediaID) (map[string]string, error) {
	if mediaID == "" || s.externalIDs == nil {
		return nil, nil
	}
	ids, err := s.externalIDs.MediaExternalIDs(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(ids))
	for _, id := range ids {
		scheme := strings.TrimSpace(id.Scheme)
		value := strings.TrimSpace(id.Value)
		if scheme == "" || value == "" {
			continue
		}
		if _, exists := out[scheme]; !exists {
			out[scheme] = value
		}
	}
	return out, nil
}

func (s *Service) searchCustomMetadata(ctx context.Context, src CustomMetadataSource, pluginID, query string, mediaID store.MediaID, year int) ([]Candidate, error) {
	libraryID, err := s.mediaLibraryForID(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	var mediaClass string
	if mediaID != "" {
		if class, ok := s.mediaClass(ctx, mediaID); ok {
			mediaClass = string(class)
		}
	}
	externalIDs, err := s.mediaExternalIDMap(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	extCandidates, err := src.SearchMetadata(ctx, libraryID, pluginID, query, year, mediaClass, externalIDs)
	if err != nil {
		return nil, err
	}
	if year > 0 && len(extCandidates) == 0 {
		if extCandidates, err = src.SearchMetadata(ctx, libraryID, pluginID, query, 0, mediaClass, externalIDs); err != nil {
			return nil, err
		}
	}
	candidates := make([]Candidate, len(extCandidates))
	for i, ec := range extCandidates {
		candidates[i] = candidateFromExternal(ec)
	}
	return candidates, nil
}

func candidateFromExternal(ec ExternalMetadataCandidate) Candidate {
	c := Candidate{
		ID:      ec.ExternalID,
		Title:   ec.Title,
		Summary: ec.Summary,
		Year:    ec.Year,
	}
	if strings.TrimSpace(ec.ImageURL) != "" {
		c.Artwork = map[string]string{artwork.SlotPoster: strings.TrimSpace(ec.ImageURL)}
	}
	if len(ec.Fields) > 0 {
		c.Sequence = fieldInt(ec.Fields, "sequence")
		c.Index = fieldInt(ec.Fields, "index")
		c.Popularity = fieldFloat(ec.Fields, "popularity")
	}
	return c
}

func (s *Service) lookupCustomMetadata(ctx context.Context, src CustomMetadataSource, pluginID, scraperID, candidateID string, mediaID store.MediaID) (result scrape.Result, fields []store.MediaField, externalIDs map[string]string, err error) {
	if strings.TrimSpace(candidateID) == "" {
		return scrape.Result{}, nil, nil, errors.New("identify: candidate ID is required")
	}
	libraryID, err := s.mediaLibraryForID(ctx, mediaID)
	if err != nil {
		return scrape.Result{}, nil, nil, err
	}
	effectiveID := effectiveCustomScraperID(scraperID)
	scheme := s.candidateSchemes[candidateSchemeKey{pluginID: pluginID, scraperID: effectiveID}]
	if scheme == "" {
		scheme = s.candidateSchemes[candidateSchemeKey{pluginID: pluginID, scraperID: scraperID}]
	}
	doc, err := src.FetchMetadata(ctx, libraryID, pluginID, candidateID, scheme, mediaID, "")
	if err != nil {
		return scrape.Result{}, nil, nil, err
	}
	result = resultFromExternalDocument(candidateID, doc)
	fields = normalizeCustomMediaFields(doc.Fields)
	if len(doc.ExternalIDs) > 0 {
		externalIDs = maps.Clone(doc.ExternalIDs)
	}
	return result, fields, externalIDs, nil
}

func resultFromExternalDocument(fallbackID string, doc ExternalMetadataDocument) scrape.Result {
	id := strings.TrimSpace(doc.ExternalID)
	if id == "" {
		id = fallbackID
	}
	fields := map[string]any{}
	if title := strings.TrimSpace(doc.Title); title != "" {
		fields["title"] = title
	}
	if summary := strings.TrimSpace(doc.Summary); summary != "" {
		fields["summary"] = summary
	}
	if doc.Year > 0 {
		fields["year"] = doc.Year
	}
	var art map[string]string
	if img := strings.TrimSpace(doc.ImageURL); img != "" {
		art = map[string]string{artwork.SlotPoster: img}
	}
	return scrape.Result{
		ID:      id,
		Fields:  fields,
		Artwork: art,
	}
}

func normalizeCustomMediaFields(in []store.MediaField) []store.MediaField {
	if len(in) == 0 {
		return nil
	}
	byName := make(map[string]store.MediaField, len(in))
	for _, field := range in {
		name := strings.TrimSpace(field.Name)
		if name == "" {
			continue
		}
		field.Name = name
		byName[name] = field
	}
	if len(byName) == 0 {
		return nil
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]store.MediaField, len(names))
	for i, name := range names {
		out[i] = byName[name]
	}
	return out
}

func (s *Service) persistCustomExternalIDs(ctx context.Context, mediaID store.MediaID, externalIDs map[string]string) {
	if len(externalIDs) == 0 {
		return
	}
	writer, ok := s.store.(externalIDWriter)
	if !ok {
		return
	}
	schemes := make([]string, 0, len(externalIDs))
	for scheme := range externalIDs {
		schemes = append(schemes, scheme)
	}
	sort.Strings(schemes)
	for _, scheme := range schemes {
		trimmedScheme := strings.TrimSpace(scheme)
		value := strings.TrimSpace(externalIDs[scheme])
		if trimmedScheme == "" || value == "" {
			continue
		}
		if err := writer.AddMediaExternalID(ctx, mediaID, trimmedScheme, value); err != nil {
			slog.Debug("identify: custom metadata external ID write failed",
				"media", string(mediaID), "scheme", trimmedScheme, "error", err.Error())
		}
	}
}
