package mediahttp

import (
	"context"
	"net/http"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// guestRecheckInterval bounds how long a response outlives its guest link.
const guestRecheckInterval = time.Second

// guardGuestResponse cuts a response in progress soon after its guest link
// stops admitting it (CORE-5112): one direct-play response can last as long as
// the film. It also keeps the viewer's place while bytes flow. For any other
// scope it does nothing.
func (h *Handler) guardGuestResponse(w http.ResponseWriter, r *http.Request, scope auth.Scope, mediaID store.MediaID) (*http.Request, func()) {
	if scope.GuestLinkID == "" {
		return r, func() {}
	}
	ctx, cancel := context.WithCancel(r.Context())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(guestRecheckInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := h.auth.MediaByteScope(ctx, scope.SessionID, mediaID); err != nil {
					cancel()
					return
				}
			}
		}
	}()
	restore := interruptResponseWritesOnContextDone(ctx, w)
	return r.WithContext(ctx), func() {
		restore()
		cancel()
		<-finished
	}
}
