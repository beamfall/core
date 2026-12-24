package store

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The PIN grid is the TV "pick from four" entry aid: for each character of an
// adult Profile's entry PIN, four options in the fixed order up, down, left,
// right, one of them correct.
//
// A grid narrows a PIN to 4^length candidates, so beside the verifier it would
// make an offline search trivial. It therefore lives in its own 0600 file
// under <DataDir>/pin-grid, which backups and exports do not read. The HMAC
// secret lives in the catalog and is backed up: alone it reveals nothing, and
// keeping it means the grid rebuilt after a restore is the same grid, so an
// observer cannot intersect two different ones.
const (
	pinGridDir       = "pin-grid"
	pinGridSecretKey = "profile.pin_grid_secret" // #nosec G101 -- config row name, not a credential.
	pinGridVersion   = 1
	pinGridOptions   = 4
	pinGridMinLength = 6
	pinGridMaxLength = 20 // the TV keypad's cap

	// A wrong entry drawn entirely from the grid is the only guess worth
	// making for someone who holds it, so those guesses have their own budget:
	// one per Device, so a spent TV does not lock the others out, under a cap
	// across Devices, so further Devices buy no further guesses. Neither is
	// cleared by a success; both restart only when the PIN changes.
	pinGridGuessAction       = "profile-entry-grid"
	pinGridDeviceGuessLimit  = 10
	pinGridProfileGuessLimit = 20
	pinGridGuessWindow       = 24 * time.Hour
)

// ErrProfilePINGuessLimit is the throttle for a spent grid guess budget. It
// lasts up to pinGridGuessWindow, unlike the short entry-PIN backoff.
var ErrProfilePINGuessLimit = fmt.Errorf("grid guess limit: %w", ErrProfileEntryThrottled)

type pinGridFile struct {
	Version   int        `json:"version"`
	Verifier  string     `json:"verifier"`
	Positions [][]string `json:"positions"`
}

func pinGridVerifierDigest(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return hex.EncodeToString(sum[:])
}

func (s *Store) pinGridPath(profileID ProfileID) string {
	sum := sha256.Sum256([]byte(profileID))
	return filepath.Join(s.dataDir, pinGridDir, hex.EncodeToString(sum[:])+".json")
}

// pinGridAlphabet is the decoy pool for one character: its own class and case,
// so neither narrows the choice. PINs are case sensitive.
func pinGridAlphabet(character rune) string {
	switch {
	case character >= '0' && character <= '9':
		return "0123456789"
	case character >= 'a' && character <= 'z':
		return "abcdefghijklmnopqrstuvwxyz"
	case character >= 'A' && character <= 'Z':
		return "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	}
	return ""
}

// derivePINGrid returns nil when the PIN has no grid: too short, too long, or
// holding a character outside ASCII letters and digits.
func derivePINGrid(secret []byte, profileID ProfileID, pin string) [][]string {
	characters := []rune(pin)
	if len(characters) < pinGridMinLength || len(characters) > pinGridMaxLength {
		return nil
	}
	grid := make([][]string, 0, len(characters))
	for position, character := range characters {
		alphabet := pinGridAlphabet(character)
		if alphabet == "" {
			return nil
		}
		// One HMAC block supplies the eight draws; it depends only on the
		// Profile, position and character, never on another position.
		mac := hmac.New(sha256.New, secret)
		fmt.Fprintf(mac, "beamfall pin grid v%d\x00%s\x00%d\x00%c", pinGridVersion, profileID, position, character)
		block := mac.Sum(nil)
		draw := func(index, n int) int {
			return int(binary.BigEndian.Uint32(block[4*index:]) % uint32(n)) // #nosec G115 -- n is 2..25.
		}
		decoys := []rune(strings.ReplaceAll(alphabet, string(character), ""))
		options := []string{string(character)}
		for i := range pinGridOptions - 1 {
			pick := draw(i, len(decoys))
			options = append(options, string(decoys[pick]))
			decoys = slices.Delete(decoys, pick, pick+1)
		}
		for i := pinGridOptions - 1; i > 0; i-- {
			j := draw(pinGridOptions-1+i, i+1)
			options[i], options[j] = options[j], options[i]
		}
		grid = append(grid, options)
	}
	return grid
}

// pinGridAdmits reports whether every character of pin is offered at its position.
func pinGridAdmits(grid [][]string, pin string) bool {
	characters := []rune(pin)
	if len(grid) == 0 || len(characters) != len(grid) {
		return false
	}
	for position, character := range characters {
		if !slices.Contains(grid[position], string(character)) {
			return false
		}
	}
	return true
}

func (s *Store) pinGridSecret(ctx context.Context) ([]byte, error) {
	read := func() ([]byte, error) {
		var encoded string
		if err := s.catalogR.QueryRowContext(ctx, `SELECT value FROM server_config WHERE key = ?`, pinGridSecretKey).Scan(&encoded); err != nil {
			return nil, err
		}
		secret, err := hex.DecodeString(encoded)
		if err != nil || len(secret) != sha256.Size {
			return nil, errors.New("PIN grid secret is malformed")
		}
		return secret, nil
	}
	secret, err := read()
	if !errors.Is(err, sql.ErrNoRows) {
		return secret, err
	}
	fresh := make([]byte, sha256.Size)
	if _, err := rand.Read(fresh); err != nil {
		return nil, err
	}
	if _, err := s.catalogW.ExecContext(ctx,
		`INSERT INTO server_config(key, value, updated_at_ms) VALUES (?, ?, ?) ON CONFLICT(key) DO NOTHING`,
		pinGridSecretKey, hex.EncodeToString(fresh), timeToMillis(s.serverNow().UTC())); err != nil {
		return nil, err
	}
	return read()
}

// readPINGrid returns the grid stored for this exact verifier, or nil. Binding
// to the verifier means a changed, removed or restored PIN never serves an
// older grid.
func (s *Store) readPINGrid(profileID ProfileID, verifier string) [][]string {
	data, err := os.ReadFile(s.pinGridPath(profileID))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("PIN grid unreadable", "profile", profileID, "error", err)
		}
		return nil
	}
	var file pinGridFile
	if json.Unmarshal(data, &file) != nil || file.Version != pinGridVersion || file.Verifier != pinGridVerifierDigest(verifier) {
		return nil
	}
	return file.Positions
}

// storePINGrid replaces the Profile's grid for a PIN that matches verifier. It
// is best effort: without a grid a TV uses normal PIN entry. It must not be
// called while a catalog write transaction is open.
func (s *Store) storePINGrid(ctx context.Context, profileID ProfileID, verifier, pin string) {
	if s.readPINGrid(profileID, verifier) != nil {
		return
	}
	if err := s.writePINGrid(ctx, profileID, verifier, pin); err != nil {
		slog.Warn("PIN grid not stored", "profile", profileID, "error", err)
	}
}

func (s *Store) writePINGrid(ctx context.Context, profileID ProfileID, verifier, pin string) error {
	secret, err := s.pinGridSecret(ctx)
	if err != nil {
		return err
	}
	grid := derivePINGrid(secret, profileID, pin)
	if grid == nil {
		return s.removePINGrid(profileID)
	}
	data, err := json.Marshal(pinGridFile{Version: pinGridVersion, Verifier: pinGridVerifierDigest(verifier), Positions: grid})
	if err != nil {
		return err
	}
	path := s.pinGridPath(profileID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file 0600.
	temp, err := os.CreateTemp(filepath.Dir(path), ".grid-*")
	if err != nil {
		return err
	}
	_, writeErr := temp.Write(data)
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		return errors.Join(err, os.Remove(temp.Name()))
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return errors.Join(err, os.Remove(temp.Name()))
	}
	return nil
}

func (s *Store) removePINGrid(profileID ProfileID) error {
	err := os.Remove(s.pinGridPath(profileID))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// pinGridGuessScope names the budgets of one Device for one PIN. The Device is
// the one the server authenticated (the session's row, or the Device whose
// secret was checked), never a value the request names. Callers with no Device,
// such as integration sign-in, share the empty one.
type pinGridGuessScope struct {
	profile string // every Device's key starts with this
	device  string
}

func newPINGridGuessScope(profileID ProfileID, verifier string, device DeviceID) pinGridGuessScope {
	profile := string(profileID) + ":" + pinGridVerifierDigest(verifier)[:16] + ":"
	return pinGridGuessScope{profile: profile, device: profile + string(device)}
}

// reservePINGridGuess counts one grid-consistent guess before it is checked,
// so parallel requests cannot overrun a budget.
func (s *Store) reservePINGridGuess(ctx context.Context, scope pinGridGuessScope) (int64, error) {
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := s.serverNow().UTC()
	spent, err := pinGridBudgetSpent(ctx, tx, scope, now)
	if err != nil {
		return 0, err
	}
	if spent {
		return 0, ErrProfilePINGuessLimit
	}
	var id int64
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO auth_attempt(occurred_at_ms, action, key, success) VALUES (?, ?, ?, 0) RETURNING id`,
		timeToMillis(now), pinGridGuessAction, scope.device).Scan(&id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func pinGridBudgetSpent(ctx context.Context, q authAttemptQueryer, scope pinGridGuessScope, now time.Time) (bool, error) {
	// ';' is the byte after ':', so the range is every key under the prefix.
	end := strings.TrimSuffix(scope.profile, ":") + ";"
	rows, err := q.QueryContext(ctx,
		`SELECT key FROM auth_attempt WHERE action = ? AND key >= ? AND key < ? AND success = 0 AND occurred_at_ms > ?`,
		pinGridGuessAction, scope.profile, end, timeToMillis(now.Add(-pinGridGuessWindow)))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	device, total := 0, 0
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return false, err
		}
		total++
		if key == scope.device {
			device++
		}
	}
	return device >= pinGridDeviceGuessLimit || total >= pinGridProfileGuessLimit, rows.Err()
}

// checkProfileEntryPIN is verifyProfileEntryPINVerifier under the grid guess
// budgets. Every entry-PIN check goes through it, with the authenticated Device
// or none. Callers hold s.mu, and call storePINGrid after a success once their
// own write transaction has ended.
func (s *Store) checkProfileEntryPIN(ctx context.Context, profileID ProfileID, device DeviceID, verifier, pin string) error {
	return s.underPINGridBudget(ctx, profileID, device, verifier, pin, func() error {
		return verifyProfileEntryPINVerifier(ctx, verifier, pin)
	})
}

// underPINGridBudget runs check, which tries pin against some PIN of the
// Profile, under the guess budgets of the grid bound to its entry PIN
// verifier. A guess the grid does not admit is free, so without a grid this is
// check alone. A refusal depends on the grid and the budget only, never on
// whether pin is right.
func (s *Store) underPINGridBudget(ctx context.Context, profileID ProfileID, device DeviceID, verifier, pin string, check func() error) error {
	var reserved int64
	if pinGridAdmits(s.readPINGrid(profileID, verifier), pin) {
		var err error
		if reserved, err = s.reservePINGridGuess(ctx, newPINGridGuessScope(profileID, verifier, device)); err != nil {
			return err
		}
	}
	err := check()
	if reserved != 0 && (err == nil || errors.Is(err, ErrCredentialKDFBusy)) {
		if _, releaseErr := s.eventsW.ExecContext(context.WithoutCancel(ctx),
			`UPDATE auth_attempt SET success = 1 WHERE id = ?`, reserved); releaseErr != nil {
			slog.Error("PIN grid guess release failed", "profile", profileID, "error", releaseErr)
		}
	}
	return err
}

// ProfilePINGrid returns the Profile's grid as up, down, left, right options
// per PIN position. It returns nil when there is none to offer: no grid stored
// yet, not an adult Profile with an entry PIN, or this Device's guess budget or
// the Profile's cap is spent. The caller decides which sessions may see it and
// passes the Device it authenticated.
func (s *Store) ProfilePINGrid(ctx context.Context, profileID ProfileID, device DeviceID) ([][]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	var (
		kind     ProfileKind
		disabled int
		verifier sql.NullString
	)
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT p.kind, p.disabled, c.value
		FROM profile p
		LEFT JOIN server_config c ON c.key = ?
		WHERE p.id = ?
	`, profileEntryPINConfigKey(profileID), profileID).Scan(&kind, &disabled, &verifier)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if kind != ProfileAdult || disabled != 0 || verifier.String == "" {
		return nil, nil
	}
	grid := s.readPINGrid(profileID, verifier.String)
	if grid == nil {
		return nil, nil
	}
	spent, err := pinGridBudgetSpent(ctx, s.eventsR, newPINGridGuessScope(profileID, verifier.String, device), s.serverNow().UTC())
	if err != nil || spent {
		return nil, err
	}
	return grid, nil
}
