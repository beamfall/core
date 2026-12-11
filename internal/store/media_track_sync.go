package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// MediaTrackField is the plugin-declared Media field that mirrors the operator
// ordinal's Index for sequenced music Media (a karaoke disc track, "03"). The
// operator ordinal is authoritative for lookups; a manual edit to either side
// is copied to the other in the same transaction, so the field's sort and the
// Assign panel never show different track numbers.
const MediaTrackField = "track"

// syncOrdinalFromTrackTx copies a manual edit of the track field into the
// operator ordinal's Index. It changes nothing when the Media has no operator
// ordinal (nothing to disagree with) or the text is not a positive number.
func syncOrdinalFromTrackTx(ctx context.Context, tx *sql.Tx, id MediaID, field MediaField) error {
	if field.Name != MediaTrackField || field.Type != EntityFieldText {
		return nil
	}
	index, err := strconv.Atoi(strings.TrimSpace(field.Text))
	if err != nil || index <= 0 {
		return nil
	}
	_, err = tx.ExecContext(ctx,
		`UPDATE media_operator_ordinal SET ordinal_index = ? WHERE media_id = ? AND ordinal_index <> ?`,
		index, id, index)
	return err
}

// syncTrackFromOrdinalTx copies an operator ordinal's Index into the track
// field at the manual tier. It changes nothing when the Media carries no track
// field, so Media outside a plugin that declares one is untouched.
func syncTrackFromOrdinalTx(ctx context.Context, tx *sql.Tx, id MediaID, ordinal MediaOrdinal) error {
	if ordinal.Index <= 0 {
		return nil
	}
	exists, err := mediaFieldExistsTx(ctx, tx, id, MediaTrackField)
	if err != nil || !exists {
		return err
	}
	field := MediaField{Name: MediaTrackField, Type: EntityFieldText, Text: fmt.Sprintf("%02d", ordinal.Index)}
	_, err = upsertMediaFieldsTx(ctx, tx, id, []MediaField{field}, MutationSourceManual, false)
	return err
}
