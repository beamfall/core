package identify

import (
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// SubscriptionContainerKind finds the container kind a feed Subscription's
// items hang off and its single-holder relation to Media (CORE-3524): the
// first outermost container kind of the bundle holding Media with cardinality
// one. ok is false when the bundle declares none. Core names no kind.
func SubscriptionContainerKind(bundle plugin.Bundle) (kind plugin.EntityKind, relation string, ok bool) {
	outermost := OutermostContainerKinds(bundle)
	for _, candidate := range bundle.EntityKinds {
		if !outermost[candidate.Name] {
			continue
		}
		for _, rel := range candidate.Relations {
			if rel.ToKind == plugin.MediaKindName && rel.Cardinality == "one" {
				return candidate, rel.Name, true
			}
		}
	}
	return plugin.EntityKind{}, "", false
}

// SubscriptionContainerID is the stable ID of the container Entity published
// for a Subscription in its Library.
func SubscriptionContainerID(library store.LibraryID, kind string, id store.SubscriptionID) store.EntityID {
	return EntityIDForName(library, kind, "subscription:"+string(id))
}
