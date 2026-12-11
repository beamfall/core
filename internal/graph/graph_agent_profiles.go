//go:build !beamfall_appstore && !beamfall_noagent

package graph

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"runtime"
	"runtime/pprof"
	"slices"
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
	if name == "allocs" {
		writeAllocSpaceProfile(w)
		return scrubbedProfile(name, w.buf.String(), w.truncated)
	}
	if profile := pprof.Lookup(name); profile != nil {
		_ = profile.WriteTo(w, 1)
	}
	return scrubbedProfile(name, w.buf.String(), w.truncated)
}

// writeAllocSpaceProfile writes the allocs profile in pprof's debug=1 text form,
// with sites ordered by bytes allocated since start, largest first (CORE-3262).
// pprof's own text orders sites by bytes still in use, so a churn site whose
// buffers die young sat past the size cap and the bundle cut it off. Ordered by
// alloc_space, the cap drops only the smallest allocators.
func writeAllocSpaceProfile(w *cappedWriter) {
	var records []runtime.MemProfileRecord
	for n, _ := runtime.MemProfile(nil, true); ; {
		records = make([]runtime.MemProfileRecord, n+50)
		var ok bool
		if n, ok = runtime.MemProfile(records, true); ok {
			records = records[:n]
			break
		}
	}
	slices.SortFunc(records, func(a, b runtime.MemProfileRecord) int {
		return cmp.Compare(b.AllocBytes, a.AllocBytes)
	})
	var total runtime.MemProfileRecord
	for _, r := range records {
		total.AllocBytes += r.AllocBytes
		total.AllocObjects += r.AllocObjects
		total.FreeBytes += r.FreeBytes
		total.FreeObjects += r.FreeObjects
	}
	b := bufio.NewWriter(w)
	// pprof reads alloc == inuse as a two-column profile; keep them distinct.
	allocBytes := total.AllocBytes
	if allocBytes == total.InUseBytes() {
		allocBytes++
	}
	fmt.Fprintf(b, "heap profile: %d: %d [%d: %d] @ heap/%d\n",
		total.InUseObjects(), total.InUseBytes(), total.AllocObjects, allocBytes, 2*runtime.MemProfileRate)
	for _, r := range records {
		fmt.Fprintf(b, "%d: %d [%d: %d] @", r.InUseObjects(), r.InUseBytes(), r.AllocObjects, r.AllocBytes)
		stack := r.Stack()
		for _, pc := range stack {
			fmt.Fprintf(b, " %#x", pc)
		}
		fmt.Fprintln(b)
		frames := runtime.CallersFrames(stack)
		for {
			frame, more := frames.Next()
			fmt.Fprintf(b, "#\t%#x\t%s+%#x\t%s:%d\n", frame.PC, frame.Function, frame.PC-frame.Entry, frame.File, frame.Line)
			if !more {
				break
			}
		}
		if w.truncated {
			return
		}
	}
	_ = b.Flush()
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
