package store

import "testing"

func TestMediaOrientationOverrideAccumulatesAndClears(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	if got, err := st.MediaOrientationOverride(ctx, "media-alpha"); err != nil || got != 0 {
		t.Fatalf("initial override = %d, %v; want 0", got, err)
	}
	for _, step := range []struct{ turn, want int }{{1, 1}, {1, 2}, {-3, 3}, {1, 0}, {-1, 3}} {
		got, err := st.RotateMediaOrientation(ctx, "media-alpha", step.turn)
		if err != nil || got != step.want {
			t.Fatalf("rotate %d = %d, %v; want %d", step.turn, got, err, step.want)
		}
		read, err := st.MediaOrientationOverride(ctx, "media-alpha")
		if err != nil || read != step.want {
			t.Fatalf("read after rotate %d = %d, %v; want %d", step.turn, read, err, step.want)
		}
	}
	if _, err := st.RotateMediaOrientation(ctx, "media-missing", 1); err == nil {
		t.Fatal("rotating an unknown Media succeeded")
	}
}
