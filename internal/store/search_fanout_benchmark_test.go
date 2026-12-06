package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
)

const searchBenchmarkRowsPerLibrary = 8

// BenchmarkSearchManyPlaneSQL exercises actual public, readable Encrypted
// Library, and sealed Encrypted Library SQLite paths. Nine readable physical
// planes force the eight-worker fanout to schedule more than one wave; sealed
// planes remain in the caller's filter but must never be opened or queried.
func BenchmarkSearchManyPlaneSQL(b *testing.B) {
	ctx := context.Background()
	st, err := OpenOwner(ctx, migratedDataDir(b), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })

	const (
		publicLibraries   = 8
		unsealedLibraries = 8
		sealedLibraries   = 4
	)
	allowed := make([]LibraryID, 0, publicLibraries+unsealedLibraries+sealedLibraries)
	for plane := range publicLibraries {
		libraryID := LibraryID(fmt.Sprintf("library-search-public-%02d", plane))
		allowed = append(allowed, libraryID)
		seedSearchBenchmarkLibrary(b, ctx, st.catalogW, libraryID, plane)
	}
	for plane := range unsealedLibraries + sealedLibraries {
		libraryID := LibraryID(fmt.Sprintf("library-search-encrypted-%02d", plane))
		allowed = append(allowed, libraryID)
		if _, err := st.catalogW.ExecContext(ctx, `INSERT INTO library(id, title, plugin_id, is_restricted) VALUES (?, ?, 'photos', 0)`, libraryID, fmt.Sprintf("Encrypted search %02d", plane)); err != nil {
			b.Fatal(err)
		}
		if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
			b.Fatal(err)
		}
		if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, copyEncryptedLibraryDBCipher{}); err != nil {
			b.Fatal(err)
		}
		seedSearchBenchmarkRows(b, ctx, st.encryptedDBs[libraryID].writer, libraryID, publicLibraries+plane)
		if plane >= unsealedLibraries {
			if err := st.SealEncryptedLibraryDB(ctx, libraryID, copyEncryptedLibraryDBCipher{}); err != nil {
				b.Fatal(err)
			}
		}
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
	b.Run("canceled-fanout", func(b *testing.B) {
		for range b.N {
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := st.SearchMedia(canceled, filter, "needle title", 50); !errors.Is(err, context.Canceled) {
				b.Fatalf("canceled search error = %v, want context.Canceled", err)
			}
		}
	})
}

type searchBenchmarkExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func seedSearchBenchmarkLibrary(b *testing.B, ctx context.Context, db searchBenchmarkExecer, libraryID LibraryID, plane int) {
	b.Helper()
	if _, err := db.ExecContext(ctx, `INSERT INTO library(id, title, plugin_id, is_restricted) VALUES (?, ?, 'photos', 0)`, libraryID, fmt.Sprintf("Public search %02d", plane)); err != nil {
		b.Fatal(err)
	}
	seedSearchBenchmarkRows(b, ctx, db, libraryID, plane)
}

func seedSearchBenchmarkRows(b *testing.B, ctx context.Context, db searchBenchmarkExecer, libraryID LibraryID, plane int) {
	b.Helper()
	for row := range searchBenchmarkRowsPerLibrary {
		for _, kind := range []string{"actor", "studio", "category", "benchmark-entity"} {
			entityID := fmt.Sprintf("%s-%02d-%02d", kind, plane, row)
			title := fmt.Sprintf("Needle %02d %02d", plane, row)
			if _, err := db.ExecContext(ctx, `INSERT INTO entity(id, library_id, kind, title) VALUES (?, ?, ?, ?)`, entityID, libraryID, kind, title); err != nil {
				b.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, `INSERT INTO entity_fts(entity_id, title, fields) VALUES (?, ?, '')`, entityID, title); err != nil {
				b.Fatal(err)
			}
		}
		mediaID := MediaID(fmt.Sprintf("media-search-%02d-%02d", plane, row))
		if _, err := db.ExecContext(ctx, `INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class) VALUES (?, ?, ?, 60, 'mkv', 'h264', 'video')`, mediaID, libraryID, fmt.Sprintf("Needle title %02d %02d", plane, row)); err != nil {
			b.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO media_field_text(media_id, field, field_type, value) VALUES (?, 'place', 'text', ?)`, mediaID, fmt.Sprintf("Customneedle %02d %02d", plane, row)); err != nil {
			b.Fatal(err)
		}
	}
}
