package store

import (
	"database/sql"
	"testing"
)

func TestFileTemplateSecondHopDirections(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE entity (id TEXT PRIMARY KEY, title TEXT);
		CREATE TABLE entity_relation (relation TEXT, from_entity_id TEXT, to_entity_id TEXT, attributes TEXT, sort_order INTEGER);
		CREATE TABLE entity_field_text (entity_id TEXT, field TEXT, value TEXT);
		INSERT INTO entity_field_text VALUES ('a','code','A1'), ('b','code','B2'), ('c','code','C3');
		INSERT INTO entity VALUES ('a','First'), ('b','Second'), ('c','Incoming'), ('d','Unrelated');
		INSERT INTO entity_relation VALUES
			('parent','root','b',NULL,2),
			('parent','root','a','{"rank":3}',1),
			('group','c','root',NULL,5),
			('group','root','a',NULL,1),
			('other','d','b',NULL,0),
			('leaf','root',NULL,NULL,0);
	`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := loadSecondHopRelationsSQL(t.Context(), db, "root")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["parent"].Title != "First" || got["parent"].Attrs["rank"] != "3" || got["group"].Title != "Incoming" {
		t.Fatalf("unexpected second hop: %+v", got)
	}
	if got["parent"].Fields["code"] != "A1" || got["group"].Fields["code"] != "C3" {
		t.Fatalf("second hop fields = %+v", got)
	}
}
