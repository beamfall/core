package identify

import (
	"reflect"
	"testing"

	"github.com/beamfall/core/internal/scrape"
)

func TestCandidateFromResultCarriesOriginCountriesAndSeasonCount(t *testing.T) {
	for _, test := range []struct {
		name    string
		fields  map[string]any
		origin  []string
		seasons int
	}{
		{"absent", map[string]any{"title": "Shameless"}, nil, 0},
		{"list", map[string]any{"originCountries": []any{"GB", " ", "IE"}, "seasonCount": 11.0}, []string{"GB", "IE"}, 11},
		{"typed list", map[string]any{"originCountries": []string{"US"}, "seasonCount": 3}, []string{"US"}, 3},
		{"csv", map[string]any{"originCountries": "GB, US", "seasonCount": "2"}, []string{"GB", "US"}, 2},
		{"negative count", map[string]any{"seasonCount": -4}, nil, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := candidateFromResult(scrape.Result{ID: "1", Fields: test.fields})
			if !reflect.DeepEqual(got.OriginCountries, test.origin) || got.SeasonCount != test.seasons {
				t.Errorf("origin = %#v, seasons = %d; want %#v, %d", got.OriginCountries, got.SeasonCount, test.origin, test.seasons)
			}
		})
	}
}
