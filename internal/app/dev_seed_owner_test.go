package app

import (
	"context"
	"testing"

	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/store"
)

// CORE-1244: serve -seed development designates profile-default as owner once,
// and leaves other seeds and existing owners alone.
func TestDesignateDevelopmentSeedOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	open := func(profile store.SeedProfile) *store.Store {
		st, err := store.Open(ctx, t.TempDir(), store.Options{SeedProfile: profile})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	st := open(store.SeedProfileDevelopment)
	if err := designateDevelopmentSeedOwner(ctx, st, config.Config{SeedProfile: "conformance"}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := st.OwnerDesignated(ctx); ok {
		t.Fatal("non-development seed designated an owner")
	}
	if err := designateDevelopmentSeedOwner(ctx, st, config.Config{SeedProfile: "development"}); err != nil {
		t.Fatal(err)
	}
	if owned, err := st.ProfileIsOwner(ctx, "profile-default"); err != nil || !owned {
		t.Fatalf("ProfileIsOwner = (%v, %v), want (true, nil)", owned, err)
	}
	if err := designateDevelopmentSeedOwner(ctx, st, config.Config{SeedDevelopmentData: true}); err != nil {
		t.Fatal(err)
	}
}
