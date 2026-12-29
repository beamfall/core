package testparallel

import (
	"flag"
	"testing"
)

func TestLimit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		def  int
		args []string
		want int
	}{
		{"lowers a larger default", 32, nil, 4},
		{"keeps a smaller default", 2, nil, 2},
		{"keeps an explicit larger value", 32, []string{"-test.parallel=16"}, 16},
		{"keeps an explicit smaller value", 32, []string{"-test.parallel=1"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			flags := flag.NewFlagSet("test", flag.ContinueOnError)
			got := flags.Int("test.parallel", tc.def, "")
			if err := flags.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			limit(flags, 4)
			if *got != tc.want {
				t.Fatalf("parallel = %d, want %d", *got, tc.want)
			}
		})
	}
}
