package store

import (
	"context"
	"database/sql"
	"slices"
)

// photoStackPrimaries maps each stacked photo of the Library to the primary
// of its card: stacks of every kind that share a photo merge into one card,
// fronted by the primary of the first stack (duplicate, then burst, then
// edited) that touches it. Photos in no stack are absent (CORE-0308).
func photoStackPrimaries(ctx context.Context, reader *sql.DB, libraryID LibraryID) (map[MediaID]MediaID, error) {
	candidates, err := photoStackCandidates(ctx, reader, libraryID)
	if err != nil {
		return nil, err
	}
	stacks := GroupPhotoStacks(candidates, PhotoStackOptions{})
	parent := map[MediaID]MediaID{}
	find := func(id MediaID) MediaID {
		for parent[id] != id {
			parent[id] = parent[parent[id]]
			id = parent[id]
		}
		return id
	}
	for _, stack := range stacks {
		for _, id := range stack.Members {
			if _, ok := parent[id]; !ok {
				parent[id] = id
			}
		}
	}
	// front records each merged card's primary as the index of the earliest
	// stack in it; a merge keeps the earlier of the two.
	front := map[MediaID]int{}
	for i, stack := range stacks {
		root := find(stack.Primary)
		if _, ok := front[root]; !ok {
			front[root] = i
		}
		for _, id := range stack.Members {
			other := find(id)
			if other == root {
				continue
			}
			if earlier, ok := front[other]; ok {
				front[root] = min(front[root], earlier)
				delete(front, other)
			}
			parent[other] = root
		}
	}
	primaries := make(map[MediaID]MediaID, len(parent))
	for id := range parent {
		primaries[id] = stacks[front[find(id)]].Primary
	}
	return primaries, nil
}

// collapsePhotoStacks keeps one card per stack among the browsed candidates:
// the stack's primary, carrying the number of its photos in the browse as
// StackCount. A stacked photo whose primary the browse filtered out stays
// its own card, so filtering never hides a photo.
func collapsePhotoStacks(candidates []libraryBrowseCandidate, primaries map[MediaID]MediaID) []libraryBrowseCandidate {
	if len(primaries) == 0 {
		return candidates
	}
	present := make(map[MediaID]int, len(candidates))
	for i, c := range candidates {
		present[c.item.ID] = i
	}
	counts := map[MediaID]int{}
	folded := func(c libraryBrowseCandidate) bool {
		primary, ok := primaries[c.item.ID]
		if !ok {
			return false
		}
		if _, shown := present[primary]; !shown {
			return false
		}
		counts[primary]++
		return primary != c.item.ID
	}
	kept := slices.DeleteFunc(candidates, folded)
	for i := range kept {
		if n := counts[kept[i].item.ID]; n > 1 {
			kept[i].item.StackCount = n
		}
	}
	return kept
}
