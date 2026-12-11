//go:build !beamfall_appstore && !beamfall_noagent

package graph

import (
	"bytes"
	"errors"
	"runtime"
	"runtime/pprof"
	"strings"

	"github.com/beamfall/core/internal/redact"
)

// profileText renders one runtime profile as bounded text. It is compiled
// only into builds that carry the agent API (CORE-4044); diagnosticsBundle
// calls it only when the operator turned agentAllowProfiles on.
func profileText(name string) DiagnosticsProfile {
	if name == "goroutine" {
		// Full stacks, the form an agent reads. runtime.Stack fills a fixed
		// buffer, so a large goroutine count never grows memory past the cap
		// (pprof's debug=2 path buffers the whole dump first).
		buf := make([]byte, diagnosticsProfileMaxBytes)
		n := runtime.Stack(buf, true)
		return scrubbedProfile(name, string(buf[:n]), n == len(buf))
	}
	w := &cappedWriter{limit: diagnosticsProfileMaxBytes}
	if profile := pprof.Lookup(name); profile != nil {
		_ = profile.WriteTo(w, 1)
	}
	return scrubbedProfile(name, w.buf.String(), w.truncated)
}

// scrubbedProfile removes the home-directory user name a build without
// -trimpath writes into every frame (CORE-0682), then re-applies the size
// bound, since the marker can be longer than the name it replaces.
func scrubbedProfile(name, text string, truncated bool) DiagnosticsProfile {
	text = redact.HomePaths(text)
	if len(text) > diagnosticsProfileMaxBytes {
		text, truncated = text[:diagnosticsProfileMaxBytes], true
	}
	return DiagnosticsProfile{Name: name, Text: strings.ToValidUTF8(text, ""), Truncated: truncated}
}

// errProfileCapReached stops a profile write once cappedWriter is full, so the
// rest of the profile is never formatted or buffered.
var errProfileCapReached = errors.New("profile size cap reached")

// cappedWriter keeps at most limit bytes and fails the write that would exceed
// it, bounding the memory a profile read can hold.
type cappedWriter struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	room := w.limit - w.buf.Len()
	if len(p) <= room {
		return w.buf.Write(p)
	}
	w.buf.Write(p[:max(room, 0)])
	w.truncated = true
	return max(room, 0), errProfileCapReached
}
