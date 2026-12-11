package auth

import (
	"context"
	"sync"
)

type resolvedScopeNoteKey struct{}

type resolvedScopeNote struct {
	mu    sync.Mutex
	scope Scope
	set   bool
}

// WithResolvedScopeNote returns a context in which the first Scope that
// ScopeFromRequest or ScopeFromScopedKeyID resolves is noted, so an audit
// record written after the request completes can name its actor (GCR-012-C).
func WithResolvedScopeNote(ctx context.Context) context.Context {
	return context.WithValue(ctx, resolvedScopeNoteKey{}, &resolvedScopeNote{})
}

// ResolvedScopeFromContext reports the Scope noted in ctx, if any.
func ResolvedScopeFromContext(ctx context.Context) (Scope, bool) {
	note, _ := ctx.Value(resolvedScopeNoteKey{}).(*resolvedScopeNote)
	if note == nil {
		return Scope{}, false
	}
	note.mu.Lock()
	defer note.mu.Unlock()
	return note.scope, note.set
}

func noteResolvedScope(ctx context.Context, scope Scope) {
	note, _ := ctx.Value(resolvedScopeNoteKey{}).(*resolvedScopeNote)
	if note == nil {
		return
	}
	note.mu.Lock()
	defer note.mu.Unlock()
	if !note.set {
		note.scope = scope
		note.set = true
	}
}
