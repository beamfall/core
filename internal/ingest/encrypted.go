package ingest

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// errNoEnclosureCipher refuses an Encrypted Library download when no cipher
// is wired: writing the enclosure unencrypted is never a fallback.
var errNoEnclosureCipher = errors.New("encrypted library downloads need an enclosure cipher")

// ingestEncryptedEntry downloads one entry of an Encrypted Library's
// Subscription (CORE-3811). The store streams the bytes into ciphertext on the
// Library's plane and binds them to the entry's Media; nothing is staged in
// plaintext and no scan job is queued, so no shared job payload names the
// download.
func (p *Poller) ingestEncryptedEntry(ctx context.Context, subscription store.Subscription, entry scrape.FeedEntry, authHeader string, now time.Time, position int) error {
	if p.enclosureCipher == nil {
		return errNoEnclosureCipher
	}
	// The feed credential is scoped to the feed origin, as for a plaintext
	// download.
	enclosureAuth := ""
	if scrape.SameOrigin(subscription.FeedURL, entry.EnclosureURL) {
		enclosureAuth = authHeader
	}
	_, err := p.store.StoreEncryptedSubscriptionEnclosure(ctx, store.EncryptedEnclosureDownload{
		SubscriptionID: subscription.ID,
		GUID:           entry.GUID,
		MIMEType:       entry.EnclosureType,
		Position:       position,
		Now:            now,
		Cipher:         p.enclosureCipher,
		Download: func(w io.Writer) error {
			_, err := p.engine.DownloadResourceAuth(ctx, entry.EnclosureURL, w, scrape.EnclosureDownloadLimit, enclosureAuth)
			return err
		},
	})
	return err
}
