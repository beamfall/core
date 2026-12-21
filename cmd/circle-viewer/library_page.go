package main

import (
	"encoding/json"
	"net/http"
	"strconv"
)

// This adapter uses the same LibraryItems query as the native grid. The caller
// has checked the live catalog grant. Never accept a library ID from the filter.
func (o *owner) libraryPage(r *http.Request, lib library, offset int, value string, out map[string]any) bool {
	var opts struct {
		Sort, Direction, Watch, Quality, Seed string
		YearFrom, YearTo, MinRating, Limit    int
		GroupFilters                          map[string]string
	}
	if json.Unmarshal([]byte(value), &opts) != nil || opts.Limit < 1 || opts.Limit > 100 || len(opts.GroupFilters) > 12 || len(opts.Seed) > 120 || (opts.Direction != "asc" && opts.Direction != "desc") {
		return false
	}
	// Never use an owner profile as an oracle for a guest filter.
	if opts.Watch != "" || opts.MinRating != 0 {
		return false
	}
	switch opts.Sort {
	case "title", "year", "added", "duration", "release-date", "audience-score", "random":
	default:
		return false
	}
	if opts.Sort == "random" && opts.Seed == "" {
		return false
	}
	vars := map[string]any{"libraryID": lib.ID, "offset": offset, "limit": opts.Limit, "query": r.URL.Query().Get("q"), "sort": opts.Sort, "direction": opts.Direction}
	for key, v := range map[string]string{"quality": opts.Quality, "seed": opts.Seed} {
		if v != "" {
			vars[key] = v
		}
	}
	for key, v := range map[string]int{"yearFrom": opts.YearFrom, "yearTo": opts.YearTo} {
		if v != 0 {
			vars[key] = v
		}
	}
	if len(opts.GroupFilters) > 0 {
		vars["groupFilters"] = opts.GroupFilters
	}
	var data struct {
		LibraryItems *struct {
			Items  []item
			Total  int
			Facets struct {
				Groupings []categoryGroup `json:"groupings"`
				Decades   []int           `json:"decades"`
				Qualities []string        `json:"qualities"`
			}
			Letters []struct {
				Letter string `json:"letter"`
				Offset int    `json:"offset"`
				Count  int    `json:"count"`
			}
		}
	}
	const query = "query LibraryItems($libraryID:String!,$sort:String,$direction:String,$offset:Int,$limit:Int,$query:String,$seed:String,$quality:String,$yearFrom:Int,$yearTo:Int,$groupFilters:Map){libraryItems(libraryID:$libraryID,sort:$sort,direction:$direction,offset:$offset,limit:$limit,query:$query,seed:$seed,quality:$quality,yearFrom:$yearFrom,yearTo:$yearTo,groupFilters:$groupFilters){total letters{letter offset count} items{browseTitleKey " + catalogFields + "} facets{groupings{kind title values} decades qualities}}}"
	if o.query(r.Context(), query, vars, &data) != nil || data.LibraryItems == nil {
		return false
	}
	page := data.LibraryItems
	if len(page.Items) > opts.Limit || page.Total < 0 {
		return false
	}
	type visibleItem struct {
		item
		PageOffset int `json:"pageOffset"`
	}
	visible := []visibleItem{}
	for index, it := range page.Items {
		if it.Library != lib.ID || it.Locked || !safeID.MatchString(it.ID) {
			continue
		}
		it.HasSpecs = it.Class == "video" || it.Class == "audio"
		visible = append(visible, visibleItem{it, index})
	}
	out["items"] = visible
	out["total"] = page.Total
	out["letters"] = page.Letters
	out["facets"] = page.Facets
	out["span"] = len(page.Items)
	out["more"] = offset+len(page.Items) < page.Total
	return true
}

// Discovery uses the owner's read-only generators. Validate the seed before
// asking for recommendations and project candidates through catalogIndex's
// same-library and visibility checks. No owner's queue is created or changed.
func (o *owner) discovery(r *http.Request, lib library, index, id string) ([]item, bool) {
	if !safeID.MatchString(id) {
		return nil, false
	}
	if index == "preset" {
		if lib.Mode != "direct" && lib.Mode != "fallback" {
			return nil, false
		}
		return o.stationItems(r, lib, "preset", id)
	}
	var seed struct{ Media item }
	ctx := r.Context()
	if o.query(ctx, "query Media($id:String!){media(id:$id){id title libraryID locked mediaClass}}", map[string]string{"id": id}, &seed) != nil || seed.Media.ID != id || seed.Media.Library != lib.ID || seed.Media.Locked {
		return nil, false
	}
	if index == "station" {
		if lib.Mode == "browse" || seed.Media.Class != "audio" {
			return nil, false
		}
		return o.stationItems(r, lib, "media", id)
	}
	var result struct{ RelatedMedia []item }
	if o.query(ctx, "query RelatedMedia($mediaID:String!,$limit:Int){relatedMedia(mediaID:$mediaID,limit:$limit){"+catalogFields+"}}", map[string]any{"mediaID": id, "limit": 12}, &result) != nil {
		return nil, false
	}
	return result.RelatedMedia, true
}

// Core validates the preset vocabulary and subtracts sealed libraries.
// Bind candidate generation and projection to the authorized library.
func (o *owner) stationItems(r *http.Request, lib library, kind, id string) ([]item, bool) {
	var result struct {
		StationGenerate struct {
			Candidates []struct{ MediaID, LibraryID, Title string }
		}
	}
	rules, err := json.Marshal(map[string]string{"libraryID": lib.ID})
	if err != nil {
		return nil, false
	}
	vars := map[string]string{"seedKind": kind, "seedID": id, "rulesJSON": string(rules)}
	if kind == "preset" && r.URL.Query().Has("hour") {
		hour, err := strconv.Atoi(r.URL.Query().Get("hour"))
		if err != nil || hour < 0 || hour > 23 {
			return nil, false
		}
		vars["tuningJSON"] = `{"hourOfDay":` + strconv.Itoa(hour) + "}"
	}
	if o.query(r.Context(), "query RadioGenerate($seedKind:String!,$seedID:String!,$rulesJSON:String!,$tuningJSON:String){stationGenerate(seedKind:$seedKind,seedID:$seedID,rulesJSON:$rulesJSON,tuningJSON:$tuningJSON){candidates{mediaID libraryID title}}}", vars, &result) != nil {
		return nil, false
	}
	items := []item{}
	for _, c := range result.StationGenerate.Candidates {
		if c.MediaID != id && c.LibraryID == lib.ID && safeID.MatchString(c.MediaID) {
			items = append(items, item{ID: c.MediaID, Library: c.LibraryID, Title: c.Title, Class: "audio"})
			if len(items) == 36 {
				break
			}
		}
	}
	return items, true
}
