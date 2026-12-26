package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
)

// userLockPrefix names a row beside a field's provenance that says a person set
// its lock by hand. A batch can lock a field at the same source, so without it
// an undo could not tell that lock from its own.
const userLockPrefix = "lock:set:"

// fieldMark is what a journal keeps of one field a batch wrote beside its
// value: who owned the field before, and what the batch left there.
type fieldMark struct {
	Field string `json:"field"`
	// Source and ParserOwned are the provenance before the batch. Source is
	// empty where the field had none.
	Source      MutationSource `json:"source,omitempty"`
	ParserOwned int            `json:"parserOwned,omitempty"`
	Identified  bool           `json:"identified,omitempty"`
	UserLock    bool           `json:"userLock,omitempty"`
	// Left is the source the batch recorded, and Wrote identifies its value.
	Left  MutationSource `json:"left"`
	Wrote string         `json:"wrote"`
}

func (m fieldMark) held() bool {
	return m.Source == MutationSourceManual || m.Source == MutationSourceLocal || m.Source == MutationSourceOperator
}

func fieldValueMark(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:8])
}

func fieldValueMarks(fields []MediaField) map[string]string {
	marks := make(map[string]string, len(fields))
	for _, field := range fields {
		marks[field.Name] = fieldValueMark(mediaFieldTombstoneValue(field))
	}
	return marks
}

func (core pathItemCoreMetadataState) valueMark(field string) string {
	switch field {
	case "title":
		return fieldValueMark(core.Title)
	case "year":
		return fieldValueMark(strconv.Itoa(core.Year))
	default:
		return fieldValueMark(core.Summary)
	}
}

// fieldMarksTx reads who owns the named fields of each Media.
func fieldMarksTx(ctx context.Context, tx *sql.Tx, ids []MediaID, names []string) (map[MediaID]map[string]fieldMark, error) {
	marks := make(map[MediaID]map[string]fieldMark, len(ids))
	if len(names) == 0 {
		return marks, nil
	}
	mirrored := slices.ContainsFunc(names, func(name string) bool { mirror, _ := lockMirror(name); return mirror != "" })
	for chunk := range slices.Chunk(ids, bulkWriteChunkSize) {
		args := make([]any, 0, len(chunk)+2*len(names))
		for _, id := range chunk {
			marks[id] = make(map[string]fieldMark, len(names))
			args = append(args, id)
		}
		in := "(?" + strings.Repeat(", ?", len(chunk)-1) + ")"
		if mirrored {
			err := eachRow(ctx, tx, func(rows *sql.Rows) error {
				var id MediaID
				var title, summary, year bool
				if err := rows.Scan(&id, &title, &summary, &year); err != nil {
					return err
				}
				marks[id]["title"] = fieldMark{Identified: title}
				marks[id]["summary"] = fieldMark{Identified: summary}
				marks[id]["year"] = fieldMark{Identified: year}
				return nil
			}, `SELECT id, title_identified, summary_identified, year_identified FROM media WHERE id IN `+in, args...)
			if err != nil {
				return nil, err
			}
		}
		for _, name := range names {
			args = append(args, name, userLockPrefix+name)
		}
		err := eachRow(ctx, tx, func(rows *sql.Rows) error {
			var id MediaID
			var field string
			var source MutationSource
			var owned int
			if err := rows.Scan(&id, &field, &source, &owned); err != nil {
				return err
			}
			name, userLock := strings.CutPrefix(field, userLockPrefix)
			mark := marks[id][name]
			if userLock {
				mark.UserLock = true
			} else {
				mark.Source, mark.ParserOwned = source, owned
			}
			marks[id][name] = mark
			return nil
		}, `SELECT media_id, field, source, parser_owned FROM media_field_provenance
			WHERE media_id IN `+in+` AND field IN (?`+strings.Repeat(", ?", 2*len(names)-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
	}
	return marks, nil
}

func eachRow(ctx context.Context, tx rowQuerier, scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// journalMarks completes the marks of the named fields for the journal of a
// batch that recorded left as their source.
func journalMarks(prior map[string]fieldMark, names []string, left MutationSource, wrote func(string) string) []fieldMark {
	marks := make([]fieldMark, len(names))
	for i, name := range names {
		mark := prior[name]
		mark.Field, mark.Left, mark.Wrote = name, left, wrote(name)
		marks[i] = mark
	}
	return marks
}

// undoFieldMarksTx gives the fields a batch wrote back to who owned them
// before. It returns those a person locked, edited or identified since, which
// the undo leaves as they are, lock and value. Any other later owner keeps the
// field too, but not the value the batch wrote.
func undoFieldMarksTx(ctx context.Context, tx *sql.Tx, id MediaID, marks []fieldMark, value func(string) string) ([]string, error) {
	names := make([]string, len(marks))
	for i, mark := range marks {
		names[i] = mark.Field
	}
	owners, err := fieldMarksTx(ctx, tx, []MediaID{id}, names)
	if err != nil {
		return nil, err
	}
	var kept []string
	for _, mark := range marks {
		now := owners[id][mark.Field]
		own := now.Source == mark.Left && now.ParserOwned == parserOwnedNone
		if now.held() && (!own || now.UserLock && !mark.UserLock || value(mark.Field) != mark.Wrote) {
			kept = append(kept, mark.Field)
			continue
		}
		if !own {
			continue
		}
		if mark.Source == "" {
			_, err = tx.ExecContext(ctx, `DELETE FROM media_field_provenance WHERE media_id = ? AND field = ?`, id, mark.Field)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE media_field_provenance SET source = ?, parser_owned = ? WHERE media_id = ? AND field = ?`,
				string(mark.Source), mark.ParserOwned, id, mark.Field)
		}
		if err != nil {
			return nil, err
		}
		if mirror, _ := lockMirror(mark.Field); mirror != "" {
			if _, err := tx.ExecContext(ctx, mirror, boolInt(mark.Identified), id); err != nil {
				return nil, err
			}
		}
	}
	return kept, nil
}
