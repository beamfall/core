package graph

import "github.com/beamfall/core/internal/searchquery"

func boundedSearchQuery(value string) (string, error) {
	value, err := searchquery.Normalize(value)
	if err != nil {
		return "", clientError(err.Error())
	}
	return value, nil
}
