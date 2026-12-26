package tagwrite

import (
	"slices"
	"testing"
	"unicode/utf16"
)

func utf16LE(text string) string {
	out := []byte{0xff, 0xfe}
	for _, unit := range utf16.Encode([]rune(text)) {
		out = append(out, byte(unit), byte(unit>>8)) //nolint:gosec // G115: the two halves of a unit.
	}
	return string(out)
}

// A list follows every move at once, and says which entries it cannot hold.
func TestEditListFollowsMovesTogether(t *testing.T) {
	const dir = "/lib/Album/"
	for _, tc := range []struct {
		name, list, text, want string
		moves                  [][2]string
		stale                  []string
	}{
		{"swap", "l.m3u", "a.mp3\nb.mp3\na.mp3\n", "b.mp3\na.mp3\nb.mp3\n", [][2]string{{"a.mp3", "b.mp3"}, {"b.mp3", "a.mp3"}}, nil},
		{"chain", "l.cue", "FILE \"a.mp3\" MP3\nFILE \"b.mp3\" MP3\nFILE \"c.mp3\" MP3\n", "FILE \"b.mp3\" MP3\nFILE \"c.mp3\" MP3\nFILE \"c.mp3\" MP3\n", [][2]string{{"a.mp3", "b.mp3"}, {"b.mp3", "c.mp3"}}, nil},
		{"other encoding, plain new name", "l.m3u", "caf\xe9.mp3\nsub/\xe9.mp3\n", "new.mp3\nsub/\xe9.mp3\n", [][2]string{{"caf\u00e9.mp3", "new.mp3"}}, nil},
		{"other encoding, folder kept", "l.m3u", "\xe9\\caf\xe9.mp3\n", "\xe9\\new.mp3\n", [][2]string{{"\u00e9/caf\u00e9.mp3", "\u00e9/new.mp3"}}, nil},
		{"other encoding, accented new name", "l.m3u", "caf\xe9.mp3\nb.mp3\n", "", [][2]string{{"caf\u00e9.mp3", "th\u00e9.mp3"}, {"b.mp3", "\u00e9.mp3"}}, []string{"b.mp3", "caf\u00e9.mp3"}},
		{"unknown encoding", "l.m3u", "\xb3\xf3d\x9f.mp3\n", "", [][2]string{{"\u0142\u00f3d\u017a.mp3", "new.mp3"}}, []string{"\u0142\u00f3d\u017a.mp3"}},
		{"unknown encoding, other file", "l.m3u", "\xb3\xf3d\x9f 2.mp3\n", "", [][2]string{{"\u0142\u00f3d\u017a.mp3", "new.mp3"}}, nil},
		{"UTF-16", "l.m3u", utf16LE("\u00e9.mp3\r\nb.mp3\r\n"), utf16LE("\u017a.mp3\r\nb.mp3\r\n"), [][2]string{{"\u00e9.mp3", "\u017a.mp3"}}, nil},
		{"quote in a sheet", "l.cue", "FILE \"a.mp3\" MP3\n", "", [][2]string{{"a.mp3", "a\"b.mp3"}}, []string{"a.mp3"}},
		{"space at the end", "l.m3u", "a.mp3\n", "", [][2]string{{"a.mp3", "a "}}, []string{"a.mp3"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var moves MediaMoves
			for _, m := range tc.moves {
				moves.Add(dir+m[0], dir+m[1], false)
			}
			if tc.want == "" {
				tc.want = tc.text
			}
			for i := range tc.stale {
				tc.stale[i] = dir + tc.stale[i]
			}
			edit := EditList([]byte(tc.text), dir+tc.list, dir+tc.list, &moves)
			if string(edit.Text) != tc.want || !slices.Equal(edit.Stale, tc.stale) {
				t.Errorf("got  %q, stale %q\nwant %q, stale %q", edit.Text, edit.Stale, tc.want, tc.stale)
			}
		})
	}
}
