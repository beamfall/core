package main

import (
	"net/http"
	"strconv"
	"strings"
)

// Resolve every descent against the same visible, plugin-declared browse page.
// A client-provided entity ID alone never authorizes metadata or artwork.
func (o *owner) containerIndex(w http.ResponseWriter, r *http.Request, lib library, offset int, out map[string]any) (bool, bool) {
	ctx := r.Context()
	q := r.URL.Query()
	kind, id, part := q.Get("kind"), q.Get("value"), q.Get("part")
	if strings.TrimSpace(kind) == "" {
		return false, false
	}
	var data struct {
		LibraryEntities struct {
			Kind  string
			Total int
			Items []item
		}
	}
	role := q.Get("role")
	search := strings.TrimSpace(q.Get("q"))
	if search != "" {
		out["search"] = search
	}
	if role != "" {
		if !safeID.MatchString(role) || !safeID.MatchString(kind) || !o.declaredCredit(r, lib.ID, kind, role) {
			return false, false
		}
		var d struct{ SourceItems []item }
		if o.query(ctx, "query SourceItems($libraryID:String!,$entityKind:String,$creditRole:String,$offset:Int){sourceItems(kind:\"entity-items\",libraryID:$libraryID,entityKind:$entityKind,creditRole:$creditRole,offset:$offset,limit:37){id title locked libraryID}}", map[string]any{"libraryID": lib.ID, "entityKind": kind, "creditRole": role, "offset": offset}, &d) != nil {
			return false, false
		}
		data.LibraryEntities.Kind = kind
		data.LibraryEntities.Total = offset + len(d.SourceItems)
		for i, it := range d.SourceItems {
			if i < 36 && it.Library == lib.ID {
				data.LibraryEntities.Items = append(data.LibraryEntities.Items, it)
			}
		}
	} else if o.query(ctx, "query LibraryEntities($libraryID:String!,$kind:String,$offset:Int,$query:String){libraryEntities(libraryID:$libraryID,kind:$kind,query:$query,offset:$offset,limit:36){kind total items{id title locked year}}}", map[string]any{"libraryID": lib.ID, "kind": kind, "offset": offset, "query": search}, &data) != nil {
		return false, false
	}
	page := data.LibraryEntities
	if len(page.Items) > 0 && page.Kind != kind {
		return false, false
	}
	type card struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Year  int    `json:"year,omitempty"`
	}
	cards := []card{}
	found := false
	for _, i := range page.Items {
		if i.Locked || !safeID.MatchString(i.ID) {
			continue
		}
		cards = append(cards, card{i.ID, i.Title, i.Year})
		if i.ID == id {
			found = true
		}
	}
	if id == "" && !q.Has("art") && !q.Has("part") {
		out["cards"] = cards
		out["more"] = offset+36 < page.Total
		return true, false
	}
	if !found {
		return false, false
	}
	if q.Has("art") {
		return o.serveBytes(w, r, "", "entity/artwork/"+id+"/poster"), true
	}
	var detail struct {
		Entity struct {
			ID              string
			RelatedEntities []struct {
				Direction, Archetype string
				Items                []item
			}
		}
	}
	if o.query(ctx, "query Entity($id:String!){entity(id:$id){id relatedEntities{direction archetype items{id title locked libraryID}}}}", map[string]string{"id": id}, &detail) != nil || detail.Entity.ID != id {
		return false, false
	}
	children := []card{}
	for _, group := range detail.Entity.RelatedEntities {
		if group.Direction != "child" || group.Archetype != "container" {
			continue
		}
		for _, child := range group.Items {
			if child.Library == lib.ID && !child.Locked && safeID.MatchString(child.ID) {
				children = append(children, card{child.ID, child.Title, 0})
			}
		}
	}
	if !q.Has("part") {
		out["cards"] = children
		return true, false
	}
	allowed := part == id
	for _, child := range children {
		if child.ID == part {
			allowed = true
		}
	}
	start, err := strconv.Atoi(q.Get("start"))
	if !allowed || err != nil || start < 0 || start > 1000000 {
		return false, false
	}
	var media struct{ SourceItems []item }
	if o.query(ctx, "query SourceItems($libraryID:String!,$entityID:String!,$offset:Int){sourceItems(kind:\"entity-media\",libraryID:$libraryID,entityID:$entityID,offset:$offset,limit:37){"+catalogFields+"}}", map[string]any{"libraryID": lib.ID, "entityID": part, "offset": start}, &media) != nil {
		return false, false
	}
	visible := []item{}
	for i, m := range media.SourceItems {
		if i < 36 && !m.Locked && m.Library == lib.ID && safeID.MatchString(m.ID) {
			m.HasSpecs = m.Class == "video" || m.Class == "audio"
			visible = append(visible, m)
		}
	}
	out["items"] = visible
	out["more"] = len(media.SourceItems) > 36
	return true, false
}

// A role-specific section may be absent from the unfiltered entity indexes.
// Only allow the exact kind and credit role published for this library.
func (o *owner) declaredCredit(r *http.Request, libraryID, kind, role string) bool {
	var m struct {
		Navigation []struct{ LayoutID, LibraryID string }
		Layouts    []struct {
			ID       string
			Sections []struct {
				Source struct{ Kind, EntityKind, CreditRole string }
			}
		}
	}
	if o.json(r.Context(), "manifest", nil, &m) != nil {
		return false
	}
	for _, node := range m.Navigation {
		if node.LibraryID != libraryID || node.LayoutID == "" {
			continue
		}
		for _, layout := range m.Layouts {
			if layout.ID != node.LayoutID {
				continue
			}
			for _, section := range layout.Sections {
				src := section.Source
				if src.Kind == "entity-items" && src.EntityKind == kind && src.CreditRole == role {
					return true
				}
			}
		}
	}
	return false
}
