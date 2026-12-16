package plugin

import (
	"encoding/json"
	"errors"

	"github.com/beamfall/core/internal/signatureagility"
)

func (r PluginTrustRoots) verifyCompanion(role, id string, payload []byte, ext *signatureagility.Container) error {
	name := role + id
	key, paired := r.MLDSA65[name]
	if !paired {
		return r.checkLegacyAlias(role, id)
	}
	return ext.RequireMLDSA65(signatureagility.DomainPluginArtifact, name, payload, key)
}

// Pairing follows the classical key within its role, including legacy IDs.
// An unrelated key can continue using the legacy verification path.
func (r PluginTrustRoots) checkLegacyAlias(role, id string) error {
	if len(r.MLDSA65) == 0 {
		return nil
	}
	switch role {
	case "author:":
		if key := r.Authors[id]; key != nil {
			for other, root := range r.Authors {
				if r.MLDSA65[role+other] != nil && key.Equal(root) {
					return errors.New("unpaired alias of paired author")
				}
			}
		}
	case "registry:":
		if key := r.Registries[id].PublicKey; key != nil {
			for other, root := range r.Registries {
				if r.MLDSA65[role+other] != nil && key.Equal(root.PublicKey) {
					return errors.New("unpaired alias of paired registry")
				}
			}
		}
	}
	return nil
}

// RegistryDocument checks the outer signature over the complete signed SDK
// document, including policy. Callers must still verify the inner Ed25519
// document. Never reconstruct it from a subset of its fields.
func (r PluginTrustRoots) RegistryDocument(kind string, raw []byte) ([]byte, error) {
	if len(r.MLDSA65) == 0 {
		return raw, nil
	}
	if err := RejectDuplicateJSONKeys(raw); err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	var ext *signatureagility.Container
	if inner, wrapped := fields["signed_document"]; wrapped {
		if len(fields) != 2 || fields["signature_extension"] == nil {
			return nil, errors.New("invalid signed registry envelope")
		}
		if err := json.Unmarshal(fields["signature_extension"], &ext); err != nil {
			return nil, err
		}
		if ext == nil {
			return nil, errors.New("null registry signature extension")
		}
		raw = inner
	}
	var signer struct {
		ID string `json:"registry_key_id"`
	}
	if err := json.Unmarshal(raw, &signer); err != nil {
		return nil, err
	}
	key, paired := r.MLDSA65["registry:"+signer.ID]
	if paired {
		if err := ext.RequireMLDSA65(signatureagility.DomainPluginArtifact, kind+":"+signer.ID, raw, key); err != nil {
			return nil, err
		}
	} else if err := r.checkLegacyAlias("registry:", signer.ID); err != nil {
		return nil, err
	} else if ext != nil {
		return nil, errors.New("unpaired registry signature")
	}
	return raw, nil
}
