package graph

import (
	"strings"

	"github.com/beamfall/core/internal/searchquery"
)

func boundedSearchQuery(value string) (string, error) {
	value = strings.TrimSpace(value)
	if err := searchquery.Validate(value); err != nil {
		return "", clientError(err.Error())
	}
	return value, nil
}
