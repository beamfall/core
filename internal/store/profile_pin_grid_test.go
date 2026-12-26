package store

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

const gridTestProfile ProfileID = "profile-default"

// wrongFromGrid returns a wrong PIN drawn entirely from the grid; n varies it.
func wrongFromGrid(grid [][]string, pin string, n int) string {
	out := strings.Split(pin, "")
	position := n % len(out)
	others := slices.DeleteFunc(slices.Clone(grid[position]), func(o string) bool { return o == out[position] })
	out[position] = others[(n/len(out))%len(others)]
	return strings.Join(out, "")
}

func TestPINGridDerivation(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	pin := "a7Bq29"
	grid := derivePINGrid(secret, gridTestProfile, pin)
	for position, options := range grid {
		character := rune(pin[position])
		if len(options) != 4 || !slices.Contains(options, string(character)) {
			t.Fatalf("position %d options %v", position, options)
		}
		for _, option := range options {
			if !strings.Contains(pinGridAlphabet(character), option) {
				t.Fatalf("decoy %q is not of the class and case of %q", option, character)
			}
		}
		if len(slices.Compact(slices.Sorted(slices.Values(options)))) != 4 {
			t.Fatalf("repeated option in %v", options)
		}
	}
	// An option set depends only on its own position and character.
	other := derivePINGrid(secret, gridTestProfile, "a1Cz29")
	for _, position := range []int{0, 4, 5} {
		if !slices.Equal(grid[position], other[position]) {
			t.Fatalf("position %d changed with other positions", position)
		}
	}
	if slices.EqualFunc(grid, derivePINGrid(secret, "profile-other", pin), slices.Equal) {
		t.Fatal("grid is not per Profile")
	}
	for _, refused := range []string{"12345", "é12345", "123456789012345678901"} {
		if derivePINGrid(secret, gridTestProfile, refused) != nil {
			t.Fatalf("PIN %q must have no grid", refused)
		}
	}
}

func TestPINGridLifecycle(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	read := func() [][]string {
		grid, err := st.ProfilePINGrid(ctx, gridTestProfile, "tv")
		if err != nil {
			t.Fatal(err)
		}
		return grid
	}
	if err := st.SetProfileEntryPIN(ctx, gridTestProfile, "a7Bq29"); err != nil {
		t.Fatal(err)
	}
	first := read()
	if len(first) != 6 {
		t.Fatalf("grid = %v", first)
	}
	info, err := os.Stat(st.pinGridPath(gridTestProfile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("grid file = %v, %v", info, err)
	}
	if err := st.SetProfileEntryPIN(ctx, gridTestProfile, "135790"); err != nil {
		t.Fatal(err)
	}
	if slices.EqualFunc(first, read(), slices.Equal) {
		t.Fatal("grid survived a PIN change")
	}
	if err := st.SetProfileEntryPIN(ctx, gridTestProfile, "a7Bq29"); err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(first, read(), slices.Equal) {
		t.Fatal("same PIN gave a different grid")
	}

	// Backfill: a PIN stored before grids gains one on its next success only.
	if err := st.removePINGrid(gridTestProfile); err != nil {
		t.Fatal(err)
	}
	if err := st.VerifyProfileEntryPIN(ctx, gridTestProfile, "000000"); !errors.Is(err, ErrProfileEntryPINMismatch) {
		t.Fatal(err)
	}
	if read() != nil {
		t.Fatal("a wrong PIN stored a grid")
	}
	if err := st.VerifyProfileEntryPIN(ctx, gridTestProfile, "a7Bq29"); err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(first, read(), slices.Equal) {
		t.Fatal("backfill gave a different grid")
	}

	// A grid never outlives the verifier it was made for.
	if _, err := st.catalogW.ExecContext(ctx, `DELETE FROM server_config WHERE key = ?`, profileEntryPINConfigKey(gridTestProfile)); err != nil {
		t.Fatal(err)
	}
	if read() != nil {
		t.Fatal("grid served with no PIN")
	}
}

func TestPINGridGuessBudget(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	const pin = "246813"
	if err := st.SetProfileEntryPIN(ctx, gridTestProfile, pin); err != nil {
		t.Fatal(err)
	}
	grid, err := st.ProfilePINGrid(ctx, gridTestProfile, "tv-a")
	if err != nil {
		t.Fatal(err)
	}
	var verifier string
	if err := st.catalogR.QueryRowContext(ctx, `SELECT value FROM server_config WHERE key = ?`,
		profileEntryPINConfigKey(gridTestProfile)).Scan(&verifier); err != nil {
		t.Fatal(err)
	}
	check := func(device DeviceID, attempt string) error {
		return st.checkProfileEntryPIN(ctx, gridTestProfile, device, verifier, attempt)
	}
	served := func(device DeviceID) bool {
		t.Helper()
		got, err := st.ProfilePINGrid(ctx, gridTestProfile, device)
		if err != nil {
			t.Fatal(err)
		}
		return got != nil
	}
	spend := func(device DeviceID) {
		t.Helper()
		for i := range pinGridDeviceGuessLimit {
			// Successes neither count nor give guesses back.
			if err := check(device, pin); err != nil {
				t.Fatalf("%s: correct PIN before guess %d: %v", device, i, err)
			}
			if err := check(device, wrongFromGrid(grid, pin, i)); !errors.Is(err, ErrProfileEntryPINMismatch) {
				t.Fatalf("%s: guess %d: %v", device, i, err)
			}
		}
	}

	spend("tv-a")
	for _, attempt := range []string{pin, wrongFromGrid(grid, pin, 0)} {
		if err := check("tv-a", attempt); !errors.Is(err, ErrProfilePINGuessLimit) || !errors.Is(err, ErrProfileEntryThrottled) {
			t.Fatalf("over the Device budget: %v", err)
		}
	}
	if served("tv-a") {
		t.Fatal("a spent Device still gets the grid")
	}
	// Another Device is unaffected.
	if !served("tv-b") {
		t.Fatal("another Device lost the grid")
	}
	if err := check("tv-b", pin); err != nil {
		t.Fatalf("another Device refused: %v", err)
	}

	// The second Device reaches the cap; fresh Device IDs buy nothing more.
	spend("tv-b")
	for _, device := range []DeviceID{"tv-c", "tv-d", ""} {
		if err := check(device, wrongFromGrid(grid, pin, 1)); !errors.Is(err, ErrProfilePINGuessLimit) {
			t.Fatalf("%q bypassed the Profile cap: %v", device, err)
		}
		if served(device) {
			t.Fatalf("%q served the grid past the cap", device)
		}
	}
	if err := st.VerifyProfileEntryPIN(ctx, gridTestProfile, pin); !errors.Is(err, ErrProfilePINGuessLimit) {
		t.Fatalf("Device-less check past the cap: %v", err)
	}
	// Changing the PIN restarts both budgets.
	if err := st.SetProfileEntryPIN(ctx, gridTestProfile, "975310"); err != nil {
		t.Fatal(err)
	}
	if !served("tv-a") {
		t.Fatal("a new PIN did not restart the budget")
	}
	if err := st.VerifyProfileEntryPIN(ctx, gridTestProfile, "975310"); err != nil {
		t.Fatal(err)
	}
}

// A Profile may use one PIN for entry and Reveal, so the grid must not make a
// search for the reveal PIN cheaper either.
func TestPINGridGuessBudgetCoversReveal(t *testing.T) {
	const pin = "246813"
	setUp := func(t *testing.T, revealPIN string) (*Store, [][]string) {
		t.Helper()
		st := openSeeded(t)
		if err := st.SetProfileEntryPIN(t.Context(), gridTestProfile, pin); err != nil {
			t.Fatal(err)
		}
		if err := st.SetProfileRevealPIN(t.Context(), gridTestProfile, revealPIN); err != nil {
			t.Fatal(err)
		}
		grid, err := st.ProfilePINGrid(t.Context(), gridTestProfile, "tv-a")
		if err != nil || grid == nil {
			t.Fatal(grid, err)
		}
		return st, grid
	}
	for name, revealPIN := range map[string]string{"same PIN": pin, "other PIN": "Zx9Kq4T"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			st, grid := setUp(t, revealPIN)
			// A correct Reveal neither counts nor gives guesses back.
			for i := range pinGridDeviceGuessLimit {
				if err := st.VerifyRevealPIN(ctx, gridTestProfile, "tv-a", revealPIN); err != nil {
					t.Fatalf("correct reveal %d: %v", i, err)
				}
				if err := st.VerifyRevealPIN(ctx, gridTestProfile, "tv-a", wrongFromGrid(grid, pin, i)); !errors.Is(err, ErrRevealPINMismatch) {
					t.Fatalf("reveal guess %d: %v", i, err)
				}
			}
			// Right or wrong, a guess from the grid now gets the same answer, so
			// the refusal does not say whether the two PINs match.
			for _, attempt := range []string{pin, wrongFromGrid(grid, pin, 0)} {
				if err := st.VerifyRevealPIN(ctx, gridTestProfile, "tv-a", attempt); !errors.Is(err, ErrProfilePINGuessLimit) {
					t.Fatalf("over the budget: %v", err)
				}
			}
			var verifier string
			if err := st.catalogR.QueryRowContext(ctx, `SELECT value FROM server_config WHERE key = ?`,
				profileEntryPINConfigKey(gridTestProfile)).Scan(&verifier); err != nil {
				t.Fatal(err)
			}
			if err := st.checkProfileEntryPIN(ctx, gridTestProfile, "tv-a", verifier, pin); !errors.Is(err, ErrProfilePINGuessLimit) {
				t.Fatalf("entry after the budget went on Reveal: %v", err)
			}
			if grid, err := st.ProfilePINGrid(ctx, gridTestProfile, "tv-a"); err != nil || grid != nil {
				t.Fatalf("a spent Device still gets the grid: %v, %v", grid, err)
			}
		})
	}
	t.Run("no grid", func(t *testing.T) {
		ctx := t.Context()
		st, grid := setUp(t, pin)
		if err := st.removePINGrid(gridTestProfile); err != nil {
			t.Fatal(err)
		}
		for i := range pinGridProfileGuessLimit + 1 {
			if err := st.VerifyRevealPIN(ctx, gridTestProfile, "tv-a", wrongFromGrid(grid, pin, i)); !errors.Is(err, ErrRevealPINMismatch) {
				t.Fatalf("guess %d: %v", i, err)
			}
		}
		if err := st.VerifyRevealPIN(ctx, gridTestProfile, "tv-a", pin); err != nil {
			t.Fatal(err)
		}
	})
}
