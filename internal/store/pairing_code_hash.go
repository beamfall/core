package store

import (
	"context"
	"database/sql"
)

// hashPlaintextPairingCodes rewrites pairing codes stored before codes were
// hashed at rest, so pending ones stay redeemable. SQLite has no SHA-256, so
// this is not a SQL migration. It runs on every open and skips hashed rows: a
// stored digest is 64 lowercase hex characters, which no issued code is.
func hashPlaintextPairingCodes(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT code FROM pairing_code WHERE length(code) != 64 OR code GLOB '*[^0-9a-f]*'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var codes []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return err
		}
		codes = append(codes, code)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, code := range codes {
		if _, err := tx.ExecContext(ctx, `UPDATE pairing_code SET code = ? WHERE code = ?`, hashPairingCode(code), code); err != nil {
			return err
		}
	}
	return tx.Commit()
}
