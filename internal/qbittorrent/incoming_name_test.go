package qbittorrent

import (
	"testing"

	"github.com/beamfall/core/internal/scan"
)

// TestScanIncomingFolderNameMatchesIngest pins the scan-side dot-directory
// exemption to the folder ingest actually writes into (ADR-0020); a rename on
// either side would otherwise make imports invisible to every scan again.
func TestScanIncomingFolderNameMatchesIngest(t *testing.T) {
	if scan.IncomingFolderName != IncomingFolderName {
		t.Fatalf("scan.IncomingFolderName = %q, qbittorrent.IncomingFolderName = %q", scan.IncomingFolderName, IncomingFolderName)
	}
}
