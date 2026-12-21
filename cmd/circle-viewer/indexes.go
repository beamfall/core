package main

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
)

type categoryGroup struct {
	Kind   string            `json:"kind"`
	Title  map[string]string `json:"title"`
	Values []string          `json:"values"`
}
type sharedCollection struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"memberCount"`
}

func (o *owner) household(ctx context.Context, libraryID string) ([]sharedCollection, error) {
	var data struct {
		Collections []struct {
			sharedCollection
			LibraryID    string
			Private      *bool
			SharedWithMe bool
			TrashedAt    string
		}
	}
	if err := o.query(ctx, "query Collections($libraryID: String!) { collections(libraryID: $libraryID) { id name libraryID private sharedWithMe trashedAt memberCount } }", map[string]string{"libraryID": libraryID}, &data); err != nil {
		return nil, err
	}
	visible := []sharedCollection{}
	for _, c := range data.Collections {
		if c.LibraryID == libraryID && c.Private != nil && !*c.Private && !c.SharedWithMe && c.TrashedAt == "" && c.Name != "" && c.ID != "" {
			visible = append(visible, c.sharedCollection)
		}
	}
	return visible, nil
}

const catalogFields = "id title libraryID locked mediaClass playsAlone byline year container {id title} sequence index summary durationSeconds certification audienceScore"

// The catalog lease and current library policy have already been checked.
// A value selects a page within one group, never an arbitrary GraphQL query.
func (o *owner) catalogIndex(w http.ResponseWriter, r *http.Request, lib library, offset int) bool {
	ctx := r.Context()
	q := r.URL.Query()
	index, kind, value := q.Get("index"), q.Get("kind"), q.Get("value")
	if lib.ID == "" || lib.ID != q.Get("library") || len(value) > 1024 || len(kind) > 180 || q.Has("value") && strings.TrimSpace(value) == "" {
		return false
	}
	out := map[string]any{"library": lib.ID, "plugin": lib.Plugin, "index": index}
	var entries []item
	more := false
	switch index {
	case "related", "station", "preset":
		var ok bool
		entries, ok = o.discovery(r, lib, index, value)
		if !ok {
			return false
		}
	case "library":
		if !o.libraryPage(r, lib, offset, value, out) {
			return false
		}
		value = ""
	case "browse":
		// Project only fields for visible rows. Core validates plugin-declared sort
		// and facet names for the selected library and profile.
		var opts struct {
			Sort, Direction string
			FieldFilters    map[string]string
			FacetFields     []string
		}
		if json.Unmarshal([]byte(value), &opts) != nil || len(opts.FieldFilters) > 8 || len(opts.FacetFields) > 8 {
			return false
		}
		if opts.Direction != "asc" && opts.Direction != "desc" {
			return false
		}
		switch opts.Sort {
		case "title", "added":
		default:
			if !strings.HasPrefix(opts.Sort, "field:") || !safeID.MatchString(strings.TrimPrefix(opts.Sort, "field:")) {
				return false
			}
		}
		vars := map[string]any{"libraryID": lib.ID, "sort": opts.Sort, "direction": opts.Direction, "offset": offset, "query": q.Get("q")}
		if len(opts.FieldFilters) > 0 {
			vars["fieldFilters"] = opts.FieldFilters
		}
		if len(opts.FacetFields) > 0 {
			vars["facetFields"] = opts.FacetFields
		}
		type row struct {
			BrowseTitleKey string          `json:"browseTitleKey,omitempty"`
			Position       int             `json:"position"`
			ID             string          `json:"id"`
			Library        string          `json:"libraryID"`
			Title          string          `json:"title"`
			Subtitle       json.RawMessage `json:"subtitle"`
			Duration       int             `json:"durationSeconds"`
			Class          string          `json:"mediaClass"`
			Locked         bool            `json:"locked"`
		}
		var data struct {
			LibraryItems struct {
				Letters []struct {
					Letter string `json:"letter"`
					Offset int    `json:"offset"`
					Count  int    `json:"count"`
				}
				Items  []row
				Total  int
				Facets struct {
					Fields []struct {
						Field  string   `json:"field"`
						Values []string `json:"values"`
						Counts []int    `json:"counts"`
					}
				}
			}
		}
		if o.query(ctx, "query LibraryItems($libraryID:String!,$sort:String,$direction:String,$offset:Int,$query:String,$fieldFilters:Map,$facetFields:[String!]){libraryItems(libraryID:$libraryID,sort:$sort,direction:$direction,offset:$offset,query:$query,fieldFilters:$fieldFilters,facetFields:$facetFields,limit:100){total letters{letter offset count} items{id libraryID title browseTitleKey subtitle durationSeconds mediaClass locked} facets{fields{field values counts}}}}", vars, &data) != nil {
			return false
		}
		page := data.LibraryItems
		visible := []row{}
		for index, i := range page.Items {
			i.Position = offset + index
			if !i.Locked && i.Library == lib.ID && safeID.MatchString(i.ID) {
				visible = append(visible, i)
			}
		}
		out["items"] = visible
		out["fields"] = page.Facets.Fields
		out["letters"] = page.Letters
		out["next"] = offset + len(page.Items)
		out["total"] = page.Total
		value = ""
	case "folders":
		var trail []string
		if value != "" && (json.Unmarshal([]byte(value), &trail) != nil || len(trail) > 24) {
			return false
		}
		// Walk profile-visible entries only. The guest never receives or supplies absolute paths.
		path := ""
		for depth := 0; depth <= len(trail); depth++ {
			var data struct {
				LibraryFolder struct {
					Folders []struct{ Name, Path string }
					Items   []item
					Total   int
				}
			}
			fields := "folders {name path}"
			if depth == len(trail) {
				fields += " total items {" + catalogFields + "}"
			}
			if o.query(ctx, "query LibraryFolder($libraryID:String!,$path:String,$offset:Int){libraryFolder(libraryID:$libraryID,path:$path,offset:$offset,limit:36){"+fields+"}}", map[string]any{"libraryID": lib.ID, "path": path, "offset": offset}, &data) != nil {
				return false
			}
			page := data.LibraryFolder
			// Core disambiguates identically named roots with their full paths.
			// Use numbered basenames for those roots on a shared connection.
			for i, f := range page.Folders {
				if strings.ContainsAny(f.Name, "/\\") {
					base := filepath.Base(strings.ReplaceAll(f.Name, "\\", "/"))
					if base == "/" || base == "." {
						base = lib.Title
					}
					page.Folders[i].Name = base + " (" + strconv.Itoa(i+1) + ")"
				}
			}
			if depth == len(trail) {
				names := []string{}
				for _, f := range page.Folders {
					names = append(names, f.Name)
				}
				out["folders"] = names
				entries = page.Items
				more = offset+36 < page.Total
				break
			}
			path = ""
			for _, f := range page.Folders {
				if f.Name == trail[depth] {
					if path != "" {
						return false
					}
					path = f.Path
				}
			}
			if path == "" {
				return false
			}
		}
	case "containers":
		ok, served := o.containerIndex(w, r, lib, offset, out)
		if !ok || served {
			return ok
		}
		value = ""
	case "shelf":
		switch kind {
		case "recently-added":
			if value != "" {
				return false
			}
		default:
			return false
		}
		var data struct{ SourceItems []item }
		if o.query(ctx, "query SourceItems($libraryID:String!,$kind:String!,$offset:Int){sourceItems(kind:$kind,libraryID:$libraryID,offset:$offset,limit:37){"+catalogFields+"}}", map[string]any{"kind": kind, "libraryID": lib.ID, "offset": offset}, &data) != nil {
			return false
		}
		entries = data.SourceItems
		more = len(entries) > 36
		if more {
			entries = entries[:36]
		}
	case "collections":
		cols, err := o.household(ctx, lib.ID)
		if err != nil {
			return false
		}
		if value == "" {
			out["collections"] = cols
			break
		}
		count := -1
		for _, c := range cols {
			if c.ID == value {
				count = c.Count
				break
			}
		}
		if count < 0 {
			return false
		}
		var data struct{ SourceItems []item }
		if o.query(ctx, "query CollectionItems($value: String, $limit: Int, $offset: Int) { sourceItems(kind: \"collection\", value: $value, limit: $limit, offset: $offset) { "+catalogFields+" } }", map[string]any{"value": value, "limit": 36, "offset": offset}, &data) != nil {
			return false
		}
		entries = data.SourceItems
		more = offset+36 < count
	case "categories":
		vars := map[string]any{"libraryID": lib.ID, "limit": 1, "offset": offset}
		fields := "facets { groupings {kind title values} }"
		if value != "" {
			if strings.TrimSpace(kind) == "" {
				return false
			}
			vars["groupFilters"] = map[string]string{kind: value}
			vars["limit"] = 36
			fields = "total items { " + catalogFields + " }"
		}
		var data struct {
			LibraryItems struct {
				Total  int
				Items  []item
				Facets struct{ Groupings []categoryGroup }
			}
		}
		if o.query(ctx, "query LibraryItems($libraryID: String!, $groupFilters: Map, $limit: Int, $offset: Int) { libraryItems(libraryID: $libraryID, groupFilters: $groupFilters, limit: $limit, offset: $offset) { "+fields+" } }", vars, &data) != nil {
			return false
		}
		if value == "" {
			out["groupings"] = data.LibraryItems.Facets.Groupings
			break
		}
		entries = data.LibraryItems.Items
		more = offset+36 < data.LibraryItems.Total
	default:
		return false
	}
	if value != "" || index == "shelf" || index == "folders" {
		visible := []item{}
		for _, it := range entries {
			if it.Library == lib.ID && !it.Locked && safeID.MatchString(it.ID) {
				it.HasSpecs = it.Class == "video" || it.Class == "audio"
				visible = append(visible, it)
			}
		}
		out["items"] = visible
		out["more"] = more
	}
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(out) == nil
}
