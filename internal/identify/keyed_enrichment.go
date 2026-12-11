package identify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// KeyedEnrichmentRefreshAfter is how long a matched entity-keyed enrichment
// stands before the job looks the Entity up again (CORE-4265). Until then a
// rescan makes no request to the enricher's provider.
const KeyedEnrichmentRefreshAfter = 30 * 24 * time.Hour

// KeyedEnricher is a bundle scraper that declares an EntityEnrichment: after
// identification, and again once KeyedEnrichmentRefreshAfter has passed, the
// job looks up each Entity of its Kind that has a value for its KeyField
// through the scraper's own endpoint, credentials and pace. FieldTypes are
// the field types the bundle declares for Kind.
type KeyedEnricher struct {
	PluginID   string
	Spec       plugin.ScraperSpec
	FieldTypes map[string]string
}

// RecordKey names the enricher's checks in the enrichment record.
func (k KeyedEnricher) RecordKey() string { return k.PluginID + "/scraper/" + k.Spec.ID }

// KeyedEnrichmentStore is the catalog surface an entity-keyed enricher needs.
type KeyedEnrichmentStore interface {
	EntitiesDueForKeyedEnrichment(ctx context.Context, pluginID, kind, keyField, enrichment string, after store.EntityID, retryBefore, refreshBefore time.Time, limit int) ([]store.EntityRef, error)
	RecordEntityEnrichment(ctx context.Context, id store.EntityID, enrichment string, matched bool, at time.Time) error
	Entity(ctx context.Context, id store.EntityID, filter store.LibraryFilter) (store.Entity, error)
	UpsertEntityKeepTitle(ctx context.Context, entity store.Entity) error
}

// EnrichmentArtwork stores an enricher's images in declared precedence;
// *artwork.Service satisfies it.
type EnrichmentArtwork interface {
	EntitySlotAccepts(id store.EntityID, slot string, source artwork.EnrichmentSource) bool
	ImportEntityEnrichedArtwork(ctx context.Context, id store.EntityID, slot string, source artwork.EnrichmentSource, data []byte) (bool, error)
}

// credentialProbe reports whether a scraper credential is configured;
// *scrape.Engine satisfies it.
type credentialProbe interface {
	CredentialAvailable(ref string) bool
}

// KeyedEnrichmentPasses returns one enrichment pass per enricher, in the
// given order.
func KeyedEnrichmentPasses(st KeyedEnrichmentStore, engine Engine, fetcher Fetcher, art EnrichmentArtwork, enrichers []KeyedEnricher, logger *slog.Logger) []EnrichmentPass {
	if logger == nil {
		logger = slog.Default()
	}
	passes := make([]EnrichmentPass, 0, len(enrichers))
	for _, enricher := range enrichers {
		if enricher.Spec.EntityEnrichment == nil {
			continue
		}
		passes = append(passes, keyedEnrichmentPass{
			st: st, engine: engine, fetcher: fetcher, art: art, logger: logger,
			enricher: enricher, lookup: enrichmentLookupSpec(enricher.Spec),
		})
	}
	return passes
}

// enrichmentLookupSpec is the scraper narrowed to its enrichment lookup: the
// enrichment's field and artwork maps on the scraper's own LookupTemplate,
// with every field kept as text for the declared-type parse.
func enrichmentLookupSpec(spec plugin.ScraperSpec) plugin.ScraperSpec {
	enrichment := spec.EntityEnrichment
	spec.FieldMap = enrichment.FieldMap
	spec.ArtworkMap = enrichment.ArtworkMap
	spec.EntityMaps = nil
	spec.ItemLookupTemplate = ""
	spec.FieldTypes = make(map[string]string, len(enrichment.FieldMap))
	for field := range enrichment.FieldMap {
		spec.FieldTypes[field] = string(store.EntityFieldText)
	}
	return spec
}

type keyedEnrichmentPass struct {
	st       KeyedEnrichmentStore
	engine   Engine
	fetcher  Fetcher
	art      EnrichmentArtwork
	logger   *slog.Logger
	enricher KeyedEnricher
	lookup   plugin.ScraperSpec
}

func (p keyedEnrichmentPass) Name() string { return p.enricher.RecordKey() }

// Due lists the Entities with a key whose last check is due. An enricher
// whose credential is not configured is skipped whole: it makes no request
// and records nothing, so it runs once the owner adds the key.
func (p keyedEnrichmentPass) Due(ctx context.Context, after store.EntityID, now time.Time, limit int) ([]store.EntityRef, error) {
	if ref := p.enricher.Spec.AuthRef; ref != "" {
		if probe, ok := p.engine.(credentialProbe); ok && !probe.CredentialAvailable(ref) {
			return nil, nil
		}
	}
	spec := p.enricher.Spec.EntityEnrichment
	return p.st.EntitiesDueForKeyedEnrichment(ctx, p.enricher.PluginID, spec.Kind, spec.KeyField, p.enricher.RecordKey(),
		after, now.Add(-EnrichmentRetryAfter), now.Add(-KeyedEnrichmentRefreshAfter), limit)
}

// Enrich looks the Entity up by its key and applies the result: declared
// fields the Entity does not have yet, and artwork slot by slot in declared
// precedence. A slot the precedence refuses is never fetched. The check is
// recorded as matched when the lookup resolved a field or an image.
func (p keyedEnrichmentPass) Enrich(ctx context.Context, ref store.EntityRef) (bool, error) {
	entity, err := p.st.Entity(ctx, ref.ID, serverFilter)
	if store.IsEntityNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	spec := p.enricher.Spec.EntityEnrichment
	key := entityKeyValue(entity, spec.KeyField)
	if key == "" {
		return false, p.record(ctx, ref.ID, false)
	}
	result, err := p.engine.Lookup(ctx, p.lookup, key)
	if err != nil {
		if status, ok := scrape.HTTPStatus(err); ok {
			switch status {
			case http.StatusNotFound, http.StatusGone:
				return false, p.record(ctx, ref.ID, false)
			case http.StatusUnauthorized, http.StatusForbidden:
				return false, fmt.Errorf("%w: %w", errEnrichmentPassStopped, err)
			}
		}
		return false, err
	}
	if err := p.applyFields(ctx, entity, result.Fields); err != nil {
		return false, err
	}
	if err := p.applyArtwork(ctx, ref.ID, result.Artwork); err != nil {
		return false, err
	}
	matched := len(result.Fields) > 0 || len(result.Artwork) > 0
	return matched, p.record(ctx, ref.ID, matched)
}

func (p keyedEnrichmentPass) record(ctx context.Context, id store.EntityID, matched bool) error {
	return p.st.RecordEntityEnrichment(ctx, id, p.enricher.RecordKey(), matched, time.Now().UTC())
}

// entityKeyValue is the Entity's value for the key field as a lookup id: a
// text or URL value as written, a number without exponent or trailing zeros.
func entityKeyValue(entity store.Entity, field string) string {
	for _, f := range entity.Fields {
		if f.Name != field {
			continue
		}
		switch f.Type {
		case store.EntityFieldText, store.EntityFieldURL:
			return strings.TrimSpace(f.Text)
		case store.EntityFieldNumber:
			return strconv.FormatFloat(f.Number, 'f', -1, 64)
		}
	}
	return ""
}

// applyFields adds the lookup's declared fields the Entity has no value for.
// Fields from identification, the owner or another enricher are never
// replaced; an unparseable value is dropped.
func (p keyedEnrichmentPass) applyFields(ctx context.Context, entity store.Entity, values map[string]any) error {
	have := make(map[string]bool, len(entity.Fields))
	for _, field := range entity.Fields {
		have[field.Name] = true
	}
	var added []store.EntityField
	for _, name := range slices.Sorted(maps.Keys(values)) {
		fieldType := p.enricher.FieldTypes[name]
		raw, ok := values[name].(string)
		if have[name] || fieldType == "" || !ok || name == p.enricher.Spec.EntityEnrichment.KeyField {
			continue
		}
		field, ok := mediaFieldFromValue(name, fieldType, raw)
		if !ok {
			continue
		}
		added = append(added, store.EntityField(field))
	}
	if len(added) == 0 {
		return nil
	}
	entity.Fields = mergeEntityFields(entity.Fields, added)
	return p.st.UpsertEntityKeepTitle(ctx, entity)
}

// applyArtwork offers each image to its slot in declared precedence. A slot
// that refuses the source is skipped before the fetch. A transient or
// cancelled fetch ends the Entity's check for a retry; any other failed
// image is logged and skipped, like identification's.
func (p keyedEnrichmentPass) applyArtwork(ctx context.Context, id store.EntityID, images map[string]string) error {
	if p.art == nil || p.fetcher == nil {
		return nil
	}
	rank := p.enricher.Spec.EntityEnrichment.ArtworkPrecedence
	for _, slot := range slices.Sorted(maps.Keys(images)) {
		if !artwork.ValidSlot(slot) {
			continue
		}
		source := artwork.EnrichmentSource{Plugin: p.enricher.PluginID, Scraper: p.enricher.Spec.ID, Rank: rank, URL: images[slot]}
		if source.URL == "" || !p.art.EntitySlotAccepts(id, slot, source) {
			continue
		}
		data, err := p.fetcher.FetchResource(ctx, source.URL)
		if err != nil {
			if ctx.Err() != nil || scrape.IsTransient(err) {
				return err
			}
			p.logger.DebugContext(ctx, "entity enrichment image skipped", "entity", id, "slot", slot, "pass", p.Name(), "error", err)
			continue
		}
		if _, err := p.art.ImportEntityEnrichedArtwork(ctx, id, slot, source, data); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			p.logger.WarnContext(ctx, "entity enrichment image not stored", "entity", id, "slot", slot, "pass", p.Name(), "error", err)
		}
	}
	return nil
}
