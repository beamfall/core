package app

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/beamfall/core/internal/nodehost"
	"github.com/beamfall/core/internal/nodehostd"
	"github.com/beamfall/core/internal/store"
)

// The operator installs a private approval containing the fingerprints checked
// at both ends and the exact approved build digest. Never trust a peer-supplied
// confirmation flag, library ID or destination path.
type originApproval struct {
	Library                 store.LibraryID
	MainPin, NodePin, Build string
}

func (a *App) configureOrigins(svc *nodehost.Service) {
	var mu sync.Mutex
	var active originApproval
	var nodeID string
	policy := nodehostd.ProductionPolicy()
	a.origins.Authorize = func(leaf *x509.Certificate, build string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		ctx := context.Background()
		reject := nodehostd.ErrOffline
		approvalFile, size, err := openOriginFile(a.cfg.DataDir, "origin-approval.json", 4096)
		if err != nil {
			return "", reject
		}
		raw, err := io.ReadAll(io.LimitReader(approvalFile, size+1))
		_ = approvalFile.Close()
		if err != nil || int64(len(raw)) != size {
			return "", reject
		}
		var approval originApproval
		if json.Unmarshal(raw, &approval) != nil || approval.Library == "" || build != approval.Build || len(build) != 64 {
			return "", reject
		}
		if _, err = hex.DecodeString(build); err != nil {
			return "", reject
		}
		mainPin, err := a.selfSigned.ServerSPKIPin(ctx)
		if err != nil || mainPin != approval.MainPin {
			return "", reject
		}
		digest := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
		pin := "sha256-" + base64.StdEncoding.EncodeToString(digest[:])
		if subtle.ConstantTimeCompare([]byte(pin), []byte(approval.NodePin)) != 1 || time.Now().After(leaf.NotAfter) || time.Now().Before(leaf.NotBefore) {
			return "", reject
		}
		id, existing, err := a.store.OriginBinding(ctx, approval.Library)
		if err != nil {
			return "", err
		}
		if id == "" {
			if !verifiedOriginBuild(a.cfg.DataDir, build) {
				return "", reject
			}

			code, err := svc.MintEnrollmentCode(true, time.Minute)
			if err != nil {
				return "", err
			}
			result, err := svc.Enroll(ctx, nodehost.EnrollRequest{
				HandshakeVersion: nodehost.EnrollmentHandshakeVersion, Code: code, NodeLeaf: leaf, OperatorConfirmedFingerprints: true,
				Contract: nodehost.ClientContract{Surface: "origin-node", BuildID: build, CoreContractRevRange: [2]nodehost.Revision{1, 1},
					FixedVocabularies: []string{"core"}, DistributionVerified: true, NodeCertSPKI: pin},
			}, policy)
			if err != nil {
				return "", err
			}
			id = result.Node.ID
			if err = a.store.BindOrigin(ctx, approval.Library, id, pin); err != nil {
				_ = svc.Revoke(true, id)
				return "", err
			}
		} else if existing != pin {
			return "", reject
		}
		record, ok, err := a.store.NodehostNode(id)
		var enrolled nodehost.EnrolledNode
		if err != nil || !ok || json.Unmarshal(record, &enrolled) != nil || enrolled.NodeCertSPKI != pin || enrolled.MainSPKIPin != mainPin {
			return "", reject
		}
		request := nodehost.SessionRequest{NodeID: id, Revision: 1, PresentedLeaf: leaf}
		if enrolled.BuildID != build {
			if !verifiedOriginBuild(a.cfg.DataDir, build) || svc.ApproveBuild(true, request, mainPin, build, policy) != nil {
				return "", reject
			}
		}
		adm, err := svc.OpenSession(request, policy)
		if err != nil || adm == nodehost.AdmitRefuse {
			return "", reject
		}
		active = approval
		nodeID = id
		return id, nil
	}
	a.origins.Import = func(ctx context.Context, id, build string, items []nodehostd.Item) error {
		mu.Lock()
		approved, bound := active, nodeID
		mu.Unlock()
		if id == "" || bound != id || approved.Build != build {
			return errors.New("unknown origin")
		}
		batch := make([]store.ImportMediaFile, 0, len(items))
		for _, m := range items {
			fp := fmt.Sprintf("%x", sha256.Sum256([]byte(id+"/"+m.Digest)))
			streams := make([]store.MediaFileStream, len(m.Streams))
			for i, track := range m.Streams {
				streams[i] = store.MediaFileStream(track)
			}
			batch = append(batch, store.ImportMediaFile{Streams: streams,
				LibraryID: approved.Library, Path: originPath(m, fp), Title: m.Title, Container: m.Container, Codec: m.Codec,
				Class: store.MediaClass(m.Class), ContentFingerprint: fp, DurationSecondsHint: m.Duration, VideoWidthHint: m.Width, VideoHeightHint: m.Height, SizeBytes: m.Size,
			})
		}
		return a.store.PublishOrigin(ctx, approved.Library, id, build, batch)
	}
}

// Preserve the leading digest for existing readers and namespace catalog
// paths by the fingerprint of the authenticated node and content.
func originPath(m nodehostd.Item, fp string) string {
	return "origin://" + m.Digest + "." + fp + "." + m.Extension
}

func originDigest(path string) string {
	digest, _, _ := strings.Cut(strings.TrimPrefix(path, "origin://"), ".")
	return digest
}

// Reject symlinks and recheck the opened file before reading operator approvals.
func openOriginFile(dir, name string, limit int64) (*os.File, int64, error) {
	before, err := os.Lstat(filepath.Join(dir, name))
	if err != nil || !before.Mode().IsRegular() {
		return nil, 0, nodehostd.ErrOffline
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	info, err := file.Stat()
	if err != nil || !os.SameFile(before, info) || info.Mode().Perm() != 0600 || info.Size() < 1 || info.Size() > limit {
		_ = file.Close()
		return nil, 0, nodehostd.ErrOffline
	}
	return file, info.Size(), nil
}

// Both initial enrollment and replacement require the same operator-staged bytes.
func verifiedOriginBuild(dir, build string) bool {
	file, size, err := openOriginFile(dir, "origin-distribution", 512<<20)
	if err != nil {
		return false
	}
	defer file.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, size+1))
	return err == nil && n == size && hex.EncodeToString(hash.Sum(nil)) == build
}
