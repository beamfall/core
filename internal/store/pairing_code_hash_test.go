package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestOpenHashesPlaintextPairingCodes(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := Open(ctx, dir, Options{SeedProfile: SeedProfileDevelopment})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// The row shape written before codes were hashed at rest.
	for code, consumed := range map[string]any{"ABCD2345": nil, "WXYZ6789": timeToMillis(now)} {
		if _, err := st.catalogW.ExecContext(ctx,
			`INSERT INTO pairing_code(code, profile_id, device_role, expires_at_ms, consumed_at_ms) VALUES (?, 'profile-default', ?, ?, ?)`,
			code, DeviceRoleViewer, timeToMillis(now.Add(time.Hour)), consumed,
		); err != nil {
			t.Fatal(err)
		}
	}

	// Two reopens: the second must not hash the digests again.
	for range 2 {
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if st, err = Open(ctx, dir, Options{}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = st.Close() })

	var plaintext int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM pairing_code WHERE code IN ('ABCD2345', 'WXYZ6789')`).Scan(&plaintext); err != nil || plaintext != 0 {
		t.Fatalf("plaintext codes = %d, %v", plaintext, err)
	}
	if _, err := st.ConsumePairingCode(ctx, "WXYZ6789", now); !errors.Is(err, ErrPairingCodeInvalid) {
		t.Fatalf("consumed code = %v, want ErrPairingCodeInvalid", err)
	}
	got, err := st.ConsumePairingCode(ctx, "ABCD2345", now)
	if err != nil || got.Code != "ABCD2345" || got.ProfileID != "profile-default" {
		t.Fatalf("pending code = %+v, %v", got, err)
	}
}
