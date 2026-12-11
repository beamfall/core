package scrape

import (
	"strings"
	"testing"
)

func TestPublicShareLink(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{"clean https", "https://example.com/shows/item-12", true},
		{"clean http", "http://www.example.org/feed.xml", true},
		{"clean with harmless query", "https://example.com/watch?v=abc&t=30", true},
		{"numeric id path", "https://example.com/items/1234567890123456789012345", true},
		{"underscore slug", "https://example.com/notes/show_notes_for_part_2_of_the_series", true},
		{"empty", "", false},
		{"userinfo", "https://alice:hunter2@example.com/feed.xml", false},
		{"user only", "https://alice@example.com/feed.xml", false},
		{"token query", "https://example.com/feed.xml?token=abc123", false},
		{"key query", "https://example.com/feed.xml?key=abc", false},
		{"auth-like query key", "https://example.com/feed.xml?feed_auth=1", false},
		{"signed url", "https://cdn.example.com/a.mp3?X-Amz-Signature=deadbeef&X-Amz-Credential=x", false},
		{"cloudfront", "https://cdn.example.com/a.mp3?Expires=1&Signature=x&Key-Pair-Id=y", false},
		{"token in fragment", "https://example.com/item#access_token=abc", false},
		{"token path", "https://example.com/private/a1B2c3D4e5F6g7H8i9J0k1L2m3/feed.xml", false},
		{"token path with extension", "https://example.com/feeds/a1B2c3D4e5F6g7H8i9J0k1L2m3.rss", false},
		{"localhost", "http://localhost/feed.xml", false},
		{"localhost subdomain", "http://media.localhost/feed.xml", false},
		{"loopback ip", "http://127.0.0.1/feed.xml", false},
		{"ipv6 loopback", "http://[::1]/feed.xml", false},
		{"private ip 10", "http://10.0.0.5/feed.xml", false},
		{"private ip 192", "https://192.168.1.20/feed.xml", false},
		{"private ip 172", "https://172.16.4.2/feed.xml", false},
		{"link local", "http://169.254.169.254/latest/meta-data", false},
		{"ipv6 ula", "http://[fd00::1]/feed.xml", false},
		{"mapped loopback", "http://[::ffff:127.0.0.1]/feed.xml", false},
		{"single label host", "http://nas/feed.xml", false},
		{"dot local", "http://nas.local/feed.xml", false},
		{"dot internal", "https://media.corp.internal/feed.xml", false},
		{"non-default port", "https://example.com:8096/feed.xml", false},
		{"ftp", "ftp://example.com/feed.xml", false},
		{"relative", "/items/12", false},
		{"javascript", "javascript:alert(1)", false},
		{"too long", "https://example.com/" + strings.Repeat("a", maxShareLinkBytes), false},
		{"control char", "https://example.com/a\nb", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := PublicShareLink(tc.raw)
			if tc.want && got != tc.raw {
				t.Fatalf("PublicShareLink(%q) = %q, want it kept", tc.raw, got)
			}
			if !tc.want && got != "" {
				t.Fatalf("PublicShareLink(%q) = %q, want \"\"", tc.raw, got)
			}
		})
	}
}

func TestParseFeedKeepsEntryLink(t *testing.T) {
	rss := `<?xml version="1.0"?><rss version="2.0"><channel><title>T</title><link>https://example.com/</link>
<item><guid>g1</guid><title>One</title><link>https://example.com/items/1</link><enclosure url="https://cdn.example.com/1.mp3" type="audio/mpeg" length="1"/></item>
</channel></rss>`
	doc, err := ParseFeed([]byte(rss))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Link != "https://example.com/" || len(doc.Entries) != 1 || doc.Entries[0].Link != "https://example.com/items/1" {
		t.Fatalf("doc link %q entries %+v", doc.Link, doc.Entries)
	}
	atom := `<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom"><title>T</title>
<entry><id>a1</id><title>One</title><link rel="alternate" href="https://example.com/a/1"/><link rel="enclosure" href="https://cdn.example.com/1.mp3"/></entry></feed>`
	doc, err = ParseFeed([]byte(atom))
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Entries) != 1 || doc.Entries[0].Link != "https://example.com/a/1" {
		t.Fatalf("atom entries %+v", doc.Entries)
	}
}
