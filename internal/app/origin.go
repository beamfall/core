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
	path := filepath.Join(a.cfg.DataDir, "origin-approval.json")
	policy := nodehostd.ProductionPolicy()
	a.origins.Authorize = func(leaf *x509.Certificate, build string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		ctx := context.Background()
		reject := nodehostd.ErrOffline
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 4096 {
			return "", reject
		}
		raw, err := os.ReadFile(path)
		var approval originApproval
		if err != nil || json.Unmarshal(raw, &approval) != nil || approval.Library == "" || build != approval.Build || len(build) != 64 {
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
			// Independently hash the operator-staged distribution before
			// enrollment. A peer declaration alone is never sufficient.
			artifact := filepath.Join(a.cfg.DataDir, "origin-distribution")
			stat, err := os.Lstat(artifact)
			if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm() != 0600 || stat.Size() < 1 || stat.Size() > 512<<20 {
				return "", reject
			}
			file, err := os.Open(artifact)
			if err != nil {
				return "", reject
			}
			hash := sha256.New()
			n, err := io.Copy(hash, io.LimitReader(file, stat.Size()+1))
			file.Close()
			verified := err == nil && n == stat.Size() && hex.EncodeToString(hash.Sum(nil)) == approval.Build
			if !verified {
				return "", reject
			}

			code, err := svc.MintEnrollmentCode(true, time.Minute)
			if err != nil {
				return "", err
			}
			result, err := svc.Enroll(ctx, nodehost.EnrollRequest{
				HandshakeVersion: nodehost.EnrollmentHandshakeVersion, Code: code, NodeLeaf: leaf, OperatorConfirmedFingerprints: true,
				Contract: nodehost.ClientContract{Surface: "origin-node", BuildID: build, CoreContractRevRange: [2]nodehost.Revision{1, 1},
					FixedVocabularies: []string{"core"}, DistributionVerified: verified, NodeCertSPKI: pin},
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
		if err != nil || !ok || json.Unmarshal(record, &enrolled) != nil || enrolled.BuildID != build || enrolled.MainSPKIPin != mainPin {
			return "", reject
		}
		adm, err := svc.OpenSession(nodehost.SessionRequest{NodeID: id, Revision: 1, PresentedLeaf: leaf}, policy)
		if err != nil || adm == nodehost.AdmitRefuse {
			return "", reject
		}
		active = approval
		nodeID = id
		return id, nil
	}
	a.origins.Import = func(ctx context.Context, id string, items []nodehostd.Item) error {
		mu.Lock()
		defer mu.Unlock()
		if id == "" || nodeID != id {
			return errors.New("unknown origin")
		}
		batch := make([]store.ImportMediaFile, 0, len(items))
		for _, m := range items {
			fp := fmt.Sprintf("%x", sha256.Sum256([]byte(id+"/"+m.Digest)))
			batch = append(batch, store.ImportMediaFile{
				LibraryID: active.Library, Path: "origin://" + m.Digest + "." + m.Extension, Title: m.Title, Container: m.Container, Codec: m.Codec,
				Class: store.MediaClass(m.Class), ContentFingerprint: fp, DurationSecondsHint: m.Duration, VideoWidthHint: m.Width, VideoHeightHint: m.Height, SizeBytes: m.Size,
			})
		}
		return a.store.PublishOrigin(ctx, active.Library, id, batch)
	}
}

func originDigest(path string) string {
	digest, _, _ := strings.Cut(strings.TrimPrefix(path, "origin://"), ".")
	return digest
}
