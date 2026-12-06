package store

import (
	"context"
	"fmt"
	"testing"
)

// BenchmarkSearchManyPlaneSQL exercises the actual SQLite paths behind every
// interactive catalog search family. It intentionally uses enough Libraries
// to cross both the per-plane fanout and merged-IN query strategies.
func BenchmarkSearchManyPlaneSQL(b *testing.B) {
	ctx := context.Background()
	st, err := OpenOwner(ctx, migratedDataDir(b), Options{SeedDevelopmentData: true})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })

	const planes = 64
	allowed := make([]LibraryID, 0, planes)
	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	for plane := range planes {
		libraryID := LibraryID(fmt.Sprintf("library-search-bench-%03d", plane))
		allowed = append(allowed, libraryID)
		if _, err := tx.ExecContext(ctx, `INSERT INTO library(id, title, plugin_id, is_restricted) VALUES (?, ?, 'photos', 0)`, libraryID, fmt.Sprintf("Search %03d", plane)); err != nil {
			b.Fatal(err)
		}
		for _, kind := range []string{"actor", "studio", "category", "benchmark-entity"} {
			entityID, title := fmt.Sprintf("%s-%03d", kind, plane), fmt.Sprintf("Needle %03d", plane)
			if _, err := tx.ExecContext(ctx, `INSERT INTO entity(id, library_id, kind, title) VALUES (?, ?, ?, ?)`, entityID, libraryID, kind, title); err != nil {
				b.Fatal(err)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO entity_fts(entity_id, title, fields) VALUES (?, ?, '')`, entityID, title); err != nil {
				b.Fatal(err)
			}
		}
		mediaID := MediaID(fmt.Sprintf("media-search-bench-%03d", plane))
		if _, err := tx.ExecContext(ctx, `INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class) VALUES (?, ?, ?, 60, 'mkv', 'h264', 'video')`, mediaID, libraryID, fmt.Sprintf("Needle title %03d", plane)); err != nil {
			b.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO media_field_text(media_id, field, field_type, value) VALUES (?, 'place', 'text', ?)`, mediaID, fmt.Sprintf("Customneedle %03d", plane)); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	if err := st.ReplaceMediaFieldSearchPolicies(ctx, []MediaFieldSearchPolicy{{PluginID: "photos", Field: "place", Type: EntityFieldText, Searchable: true}}); err != nil {
		b.Fatal(err)
	}
	filter := LibraryFilter{AllowedIDs: allowed}

	for _, kind := range []string{"actor", "studio", "category", "benchmark-entity"} {
		b.Run("prefix/"+kind, func(b *testing.B) {
			for range b.N {
				items, err := st.SearchEntitiesByName(ctx, filter, kind, "needle", 50)
				if err != nil || len(items) != 50 {
					b.Fatalf("search = %d, %v", len(items), err)
				}
			}
		})
	}
	b.Run("entity-fts", func(b *testing.B) {
		for range b.N {
			items, err := st.SearchEntities(ctx, filter, "needle", 50)
			if err != nil || len(items) != 50 {
				b.Fatalf("search = %d, %v", len(items), err)
			}
		}
	})
	b.Run("media-title", func(b *testing.B) {
		for range b.N {
			items, err := st.SearchMedia(ctx, filter, "needle title", 50)
			if err != nil || len(items) != 50 {
				b.Fatalf("search = %d, %v", len(items), err)
			}
		}
	})
	b.Run("media-custom-field", func(b *testing.B) {
		for range b.N {
			items, err := st.SearchMedia(ctx, filter, "customneedle", 50)
			if err != nil || len(items) != 50 {
				b.Fatalf("search = %d, %v", len(items), err)
			}
		}
	})
}
