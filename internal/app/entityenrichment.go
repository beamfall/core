package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// EntityEnrichment is a plugin wiring's per-Entity provider lookup
// (CORE-2884); the enrichment job applies the active ones.
type EntityEnrichment = identify.EntityEnrichment

// EnrichmentSubject is the Entity an enrichment's Query and Pick read.
type EnrichmentSubject = identify.EnrichmentSubject

// activeEntityEnrichments keeps the enrichments of activated plugins whose
// kinds, relations and scraper the plugin's bundle really declares, in
// declared order. An enrichment may run a variant of a declared scraper (other
// templates on the same endpoint), sharing its ID and so its request pace. One
// naming something undeclared is a wiring fault: it is dropped and logged
// rather than left to write relations no reader expects.
func activeEntityEnrichments(registry *plugin.Registry, enrichments []EntityEnrichment, logger *slog.Logger) []EntityEnrichment {
	if registry == nil {
		return nil
	}
	var active []EntityEnrichment
	for _, enrichment := range enrichments {
		bundle, ok := registry.Bundle(plugin.ID(enrichment.PluginID))
		if !ok {
			continue
		}
		if reason := entityEnrichmentFault(bundle, enrichment); reason != "" {
			if logger != nil {
				logger.Warn("entity enrichment dropped", "plugin", enrichment.PluginID, "key", enrichment.Key, "reason", reason)
			}
			continue
		}
		active = append(active, enrichment)
	}
	return active
}

// entityEnrichmentFault reports why the enrichment cannot run against this
// bundle, or "" when it can.
func entityEnrichmentFault(bundle plugin.Bundle, enrichment EntityEnrichment) string {
	if err := enrichment.Validate(); err != nil {
		return "incomplete enrichment"
	}
	kinds := declaredEntityFieldTypes(bundle)
	for _, kind := range []string{enrichment.Kind, enrichment.TargetKind} {
		if _, declared := kinds[kind]; !declared {
			return "undeclared entity kind " + kind
		}
	}
	specs := declaredRelationSpecs(bundle)
	relations := []struct{ from, name, to string }{
		{enrichment.Kind, enrichment.MediaRelation, plugin.MediaKindName},
		{enrichment.TargetKind, enrichment.Relation, plugin.MediaKindName},
	}
	if enrichment.ContextRelation != "" {
		relations = append(relations, struct{ from, name, to string }{enrichment.Kind, enrichment.ContextRelation, ""})
	}
	for _, relation := range relations {
		spec, declared := specs[relation.from+"\x00"+relation.name]
		if !declared || (relation.to != "" && spec.ToKind != relation.to) {
			return "relation " + relation.name + " from " + relation.from + " is not declared"
		}
	}
	for _, scraper := range bundle.Scrapers {
		if scraper.ID == enrichment.Spec.ID && scraper.Endpoint == enrichment.Spec.Endpoint {
			return ""
		}
	}
	return "scraper " + enrichment.Spec.ID + " is not declared on its endpoint"
}

// entityEnrichmentWiring is what the enrichment job runs: the plugin
// wirings' enrichments (CORE-2884) and the bundles' entity-keyed enrichers
// (CORE-4265).
type entityEnrichmentWiring struct {
	enrichments []EntityEnrichment
	keyed       []identify.KeyedEnricher
}

func (w entityEnrichmentWiring) active() bool {
	return len(w.enrichments) > 0 || len(w.keyed) > 0
}

// handler returns the enrichment job's handler: the wirings' enrichments
// first, then each keyed enricher through the scraper engine and the
// artwork service's declared precedence.
func (w entityEnrichmentWiring) handler(st *store.Store, engine *scrape.Engine, art *artwork.Service, logger *slog.Logger) jobs.Handler {
	return identify.EnrichmentHandler(st, engine, w.enrichments, logger,
		identify.KeyedEnrichmentPasses(st, engine, engine, art, w.keyed, logger)...)
}

// activeKeyedEnrichers lists the activated bundles' scrapers that declare an
// EntityEnrichment, in activation then declaration order, with the field
// types of the kind they enrich. One whose kind or key field the bundle does
// not declare is skipped; bundle validation already refuses it.
func activeKeyedEnrichers(registry *plugin.Registry) []identify.KeyedEnricher {
	var keyed []identify.KeyedEnricher
	for _, id := range registry.IDs() {
		bundle, ok := registry.Bundle(id)
		if !ok {
			continue
		}
		for _, scraper := range bundle.Scrapers {
			enrichment := scraper.EntityEnrichment
			if enrichment == nil {
				continue
			}
			types := bundle.EntityFieldTypes(enrichment.Kind)
			if types[enrichment.KeyField] == "" {
				continue
			}
			keyed = append(keyed, identify.KeyedEnricher{PluginID: string(id), Spec: scraper, FieldTypes: types})
		}
	}
	return keyed
}

// enqueueEntityEnrichment schedules the enrichment pass when any enrichment is
// active; failure to enqueue is logged, never fatal — the next scan or restart
// re-arms it.
func enqueueEntityEnrichment(ctx context.Context, st *store.Store, logger *slog.Logger, wake *jobWake, enrichments entityEnrichmentWiring) {
	if !enrichments.active() {
		return
	}
	if _, err := enqueueAndWake(ctx, st, wake, identify.NewEnrichmentJob(time.Now().UTC())); err != nil {
		logger.Warn("entity enrichment enqueue failed", "error", err)
	}
}
