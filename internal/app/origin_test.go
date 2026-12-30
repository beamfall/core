package app

import (
	"github.com/beamfall/core/internal/nodehostd"
	"testing"
)

func TestOriginCatalogNamespace(t *testing.T) {
	t.Parallel()
	m := nodehostd.Item{Digest: "same-content", Extension: "mp4"}
	a, b := originPath(m, "node-a-content"), originPath(m, "node-b-content")
	if a == b || originDigest(a) != m.Digest || originDigest(b) != m.Digest || originDigest("origin://same-content.mp4") != m.Digest {
		t.Fatal(a, b)
	}
}
