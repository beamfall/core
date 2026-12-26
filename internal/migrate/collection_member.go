package migrate

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/beamfall/core/internal/store"
)

// staticCollectionIdentity prefixes the source identity of a static Collection.
// The seam names one only by its name, and the prefix keeps that name apart
// from the opaque identities smart collections carry.
const staticCollectionIdentity = "static-name\x00"

// memberCollection is one static Collection an import builds: a source
// collection's name within the Library that owns the members. A Collection
// belongs to one Library, so a name whose members live in several Libraries
// becomes one Collection in each.
type memberCollection struct {
	libraryID store.LibraryID
	name      string
}

type collectionPlace struct {
	mediaID  store.MediaID
	position int
}

// collectionMembers gathers the static-collection memberships of a run
// (ForeignItem.CollectionMember), which arrive one per item in no useful order
// and, being library-wide, once under every source user (CORE-5105).
type collectionMembers struct {
	order  []memberCollection
	places map[memberCollection][]collectionPlace
	// index is where each Media stands in its Collection's places.
	index map[memberCollection]map[store.MediaID]int
	// rows is the index of the first source row that stated each membership.
	rows map[string]int
}

func newCollectionMembers() *collectionMembers {
	return &collectionMembers{
		places: map[memberCollection][]collectionPlace{},
		index:  map[memberCollection]map[store.MediaID]int{},
		rows:   map[string]int{},
	}
}

// firstRow returns the row that first stated a membership-only item, recording
// index when it is this one. Such an item carries nothing of its source user,
// so a repeat is the same fact again and not another item to match. An item
// that carries more, such as watch state, is never a repeat.
func (c *collectionMembers) firstRow(item ForeignItem, index int) (int, bool) {
	if collectionName(item) == "" || item.WatchState.Present || item.Rating.Present || item.Favorite {
		return index, false
	}
	key := fmt.Sprintf("%q %d %q %q", collectionName(item), item.CollectionMember.Position, item.Path, item.ExternalIDs)
	if first, ok := c.rows[key]; ok {
		return first, true
	}
	c.rows[key] = index
	return index, false
}

// add records a matched item's membership and reports whether it is new. Two
// files of one Media are one member, at the first position either states.
func (c *collectionMembers) add(ctx context.Context, st Store, item ForeignItem, mediaID store.MediaID) (bool, error) {
	name := collectionName(item)
	if name == "" {
		return false, nil
	}
	libraryID, err := st.MediaLibraryID(ctx, mediaID)
	if err != nil {
		return false, err
	}
	collection := memberCollection{libraryID: libraryID, name: name}
	index, known := c.index[collection]
	if !known {
		c.order = append(c.order, collection)
		index = map[store.MediaID]int{}
		c.index[collection] = index
	}
	places := c.places[collection]
	position := item.CollectionMember.Position
	if i, ok := index[mediaID]; ok {
		places[i].position = min(places[i].position, position)
		return false, nil
	}
	index[mediaID] = len(places)
	c.places[collection] = append(places, collectionPlace{mediaID: mediaID, position: position})
	return true, nil
}

// apply writes each Collection with its members in position order; members that
// share a position keep the order the source listed them in. The Collection ID
// is derived from the source and name, so a repeated import finds the same
// Collection and only adds members it lacks. The ID leaves out where the source
// was read from, which changes with each export, so sources of one importer that
// share a name share a Collection. It returns how many are in the trash.
func (c *collectionMembers) apply(ctx context.Context, st Store, payload Payload, now time.Time) (int, error) {
	trashed := 0
	for _, collection := range c.order {
		places := c.places[collection]
		slices.SortStableFunc(places, func(a, b collectionPlace) int { return a.position - b.position })
		members := make([]store.MediaID, len(places))
		for i, place := range places {
			members[i] = place.mediaID
		}
		owned := payload
		owned.LibraryID = string(collection.libraryID)
		written, err := st.ImportCollectionSnapshot(ctx, store.Collection{
			ID:        importedCollectionID(owned, staticCollectionIdentity+collection.name),
			LibraryID: collection.libraryID,
			Name:      collection.name,
		}, members, now)
		if err != nil {
			return 0, fmt.Errorf("collection %q: %w", collection.name, err)
		}
		if written.TrashedAt != nil {
			trashed++
		}
	}
	return trashed, nil
}

func collectionName(item ForeignItem) string {
	if !item.CollectionMember.Present {
		return ""
	}
	return strings.TrimSpace(item.CollectionMember.Name)
}
