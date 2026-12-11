package scrape

import (
	"errors"
	"strings"

	"github.com/beamfall/core/internal/plugin"
)

// FeedDocumentLink is one remote document a feed item links for a document
// kind: its URL and the media type the feed declares for it ("" when absent).
type FeedDocumentLink struct {
	URL       string
	MediaType string
}

// FeedItemDocuments resolves, for every feed item with an identity, the
// documents the plugin maps per kind (CORE-2965). The result is keyed by the
// item's GUID as ParseFeed derives it, then by document kind, with links in
// document order. Items without a GUID, links without a URL and mappings
// without an element are skipped.
func FeedItemDocuments(data []byte, mappings map[string]plugin.DocumentMapping) (map[string]map[string][]FeedDocumentLink, error) {
	if len(mappings) == 0 {
		return nil, nil
	}
	root, err := parseXML(data)
	if err != nil || len(root.children) != 1 {
		return nil, errors.New("scrape: invalid feed document")
	}
	items := findElements([]*xmlNode{root}, "item")
	entryOf := rssEntryOf
	if len(items) == 0 {
		items = findElements([]*xmlNode{root}, "entry")
		entryOf = atomEntryOf
	}
	out := map[string]map[string][]FeedDocumentLink{}
	for _, item := range items {
		entry := entryOf(item)
		if entry.GUID == "" {
			continue
		}
		for kind, mapping := range mappings {
			links := itemDocumentLinks(item, mapping)
			if len(links) == 0 {
				continue
			}
			if out[entry.GUID] == nil {
				out[entry.GUID] = map[string][]FeedDocumentLink{}
			}
			out[entry.GUID][kind] = append(out[entry.GUID][kind], links...)
		}
	}
	return out, nil
}

func itemDocumentLinks(item *xmlNode, mapping plugin.DocumentMapping) []FeedDocumentLink {
	element := strings.TrimSpace(mapping.Element)
	if element == "" {
		return nil
	}
	urlAttr := mapping.URLAttribute
	if urlAttr == "" {
		urlAttr = "url"
	}
	typeAttr := mapping.TypeAttribute
	if typeAttr == "" {
		typeAttr = "type"
	}
	var links []FeedDocumentLink
	for _, child := range item.children {
		if child.name != element {
			continue
		}
		link := FeedDocumentLink{
			URL:       strings.TrimSpace(child.attrs[urlAttr]),
			MediaType: strings.TrimSpace(child.attrs[typeAttr]),
		}
		if link.URL != "" {
			links = append(links, link)
		}
	}
	return links
}

// FeedItemResults maps each feed item with an identity through the scraper's
// "media."-namespaced FieldMap entries (CORE-3860), keyed by the item's GUID
// as ParseFeed derives it. Paths resolve inside the item, so "item.pubDate"
// reads that item's own element, and the scraper's Transforms and FieldTypes
// apply as they do for a lookup. Items that resolve no field are omitted.
func FeedItemResults(data []byte, spec plugin.ScraperSpec) (map[string]Result, error) {
	fieldMap := map[string]string{}
	for key, path := range spec.FieldMap {
		if strings.HasPrefix(key, "media.") {
			fieldMap[key] = path
		}
	}
	if len(fieldMap) == 0 {
		return nil, nil
	}
	root, err := parseXML(data)
	if err != nil || len(root.children) != 1 {
		return nil, errors.New("scrape: invalid feed document")
	}
	items := findElements([]*xmlNode{root}, "item")
	entryOf := rssEntryOf
	if len(items) == 0 {
		items = findElements([]*xmlNode{root}, "entry")
		entryOf = atomEntryOf
	}
	out := map[string]Result{}
	for _, item := range items {
		entry := entryOf(item)
		if entry.GUID == "" {
			continue
		}
		scope := &xmlNode{children: []*xmlNode{item}}
		result := mapResult(spec, fieldMap, nil, Variables{}, nil, func(path string) (any, bool) {
			value, ok := resolveXMLPath(scope, path)
			return value, ok
		})
		if len(result.Fields) > 0 {
			out[entry.GUID] = result
		}
	}
	return out, nil
}
