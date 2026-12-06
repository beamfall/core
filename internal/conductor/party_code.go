package conductor

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"strings"
	"time"

	"github.com/beamfall/core/internal/store"
)

const (
	// JoinCodeLength is the fixed character length of Watch Party shareable codes.
	JoinCodeLength = 6
	// DefaultJoinCodeTTL is the default lifetime for issued Watch Party join codes.
	DefaultJoinCodeTTL = 15 * time.Minute
	// MaxJoinCodeTTL caps how long any Watch Party join code remains valid.
	MaxJoinCodeTTL = 1 * time.Hour

	// 32-character unambiguous uppercase alphabet (omits 0, O, 1, I) so byte mod 32 has zero bias.
	joinCodeAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
)

var (
	// ErrInvalidJoinCode reports a malformed, unknown, revoked, or rotated join code.
	ErrInvalidJoinCode = errors.New("conductor: invalid watch party join code")
	// ErrJoinCodeExpired reports an expired join code.
	ErrJoinCodeExpired = errors.New("conductor: watch party join code expired")
	// ErrRevealDenied reports that the joining session is not permitted to reveal the party's content.
	ErrRevealDenied = errors.New("conductor: session cannot reveal watch party content")
)

// JoinCode holds a newly generated plaintext Watch Party join code and its expiry.
// The Registry stores only the code's SHA-256 hash.
type JoinCode struct {
	Code      string
	ExpiresAt time.Time
}

// NormalizeJoinCode strips optional whitespace/dashes, uppercases ASCII letters,
// and verifies fixed JoinCodeLength membership in the unambiguous 32-char alphabet.
func NormalizeJoinCode(raw string) (string, error) {
	var b strings.Builder
	b.Grow(JoinCodeLength)
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == '-' || c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			continue
		}
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if strings.IndexByte(joinCodeAlphabet, c) < 0 {
			return "", ErrInvalidJoinCode
		}
		b.WriteByte(c)
		if b.Len() > JoinCodeLength {
			return "", ErrInvalidJoinCode
		}
	}
	if b.Len() != JoinCodeLength {
		return "", ErrInvalidJoinCode
	}
	return b.String(), nil
}

// IssueJoinCode allocates a short shareable code for an active Watch Party,
// rotating and immediately invalidating any previous code held by that party.
// Only the current party host may issue codes.
func (r *Registry) IssueJoinCode(id string, host store.SessionID, ttl time.Duration) (JoinCode, error) {
	if ttl <= 0 {
		ttl = DefaultJoinCodeTTL
	}
	if ttl > MaxJoinCodeTTL {
		ttl = MaxJoinCodeTTL
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	g := r.groups[id]
	if g == nil {
		return JoinCode{}, ErrNoGroup
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.posture != PostureWatchParty {
		return JoinCode{}, ErrNotParty
	}
	if g.host != host {
		return JoinCode{}, ErrNotHost
	}

	const maxAttempts = 8
	for range maxAttempts {
		code, err := generateJoinCode()
		if err != nil {
			return JoinCode{}, err
		}
		hash := sha256.Sum256([]byte(code))
		if owner, collision := r.joinCodes[hash]; collision && owner != g.ID {
			continue
		}
		r.clearGroupJoinCodeLocked(g)
		expiresAt := r.now().Add(ttl)
		g.joinCodeHash = hash
		g.hasJoinCode = true
		g.joinCodeExpiresAt = expiresAt
		r.joinCodes[hash] = g.ID
		return JoinCode{Code: code, ExpiresAt: expiresAt}, nil
	}
	return JoinCode{}, errors.New("conductor: exhausted join code entropy retries")
}

// RevokeJoinCode invalidates the Watch Party's active join code. Only the host
// may revoke codes.
func (r *Registry) RevokeJoinCode(id string, host store.SessionID) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	g := r.groups[id]
	if g == nil {
		return ErrNoGroup
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.posture != PostureWatchParty {
		return ErrNotParty
	}
	if g.host != host {
		return ErrNotHost
	}
	r.clearGroupJoinCodeLocked(g)
	return nil
}

// LookupJoinCode resolves a candidate join code to its active Watch Party ID
// and MediaID without admitting the caller. Expired codes are purged and return
// ErrJoinCodeExpired.
func (r *Registry) LookupJoinCode(rawCode string) (string, store.MediaID, error) {
	code, err := NormalizeJoinCode(rawCode)
	if err != nil {
		return "", "", err
	}
	hash := sha256.Sum256([]byte(code))

	r.mu.Lock()
	defer r.mu.Unlock()

	id, ok := r.joinCodes[hash]
	if !ok {
		return "", "", ErrInvalidJoinCode
	}
	g := r.groups[id]
	if g == nil {
		delete(r.joinCodes, hash)
		return "", "", ErrInvalidJoinCode
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.posture != PostureWatchParty {
		return "", "", ErrNotParty
	}
	if !g.hasJoinCode || subtle.ConstantTimeCompare(g.joinCodeHash[:], hash[:]) != 1 {
		return "", "", ErrInvalidJoinCode
	}
	if !r.now().Before(g.joinCodeExpiresAt) {
		r.clearGroupJoinCodeLocked(g)
		return "", "", ErrJoinCodeExpired
	}
	return id, g.content, nil
}

// JoinByCode admits a member into the Watch Party identified by rawCode after
// enforcing code validity, TTL expiry, and the Watch Party Reveal intersection rule.
func (r *Registry) JoinByCode(rawCode string, profile store.ProfileID, m Member, canReveal func(store.MediaID) bool) (string, error) {
	code, err := NormalizeJoinCode(rawCode)
	if err != nil {
		return "", err
	}
	if profile == "" {
		return "", ErrWrongProfile
	}
	if m.SessionID == "" {
		return "", ErrNotMember
	}
	hash := sha256.Sum256([]byte(code))

	r.mu.Lock()
	defer r.mu.Unlock()

	id, ok := r.joinCodes[hash]
	if !ok {
		return "", ErrInvalidJoinCode
	}
	g := r.groups[id]
	if g == nil {
		delete(r.joinCodes, hash)
		return "", ErrInvalidJoinCode
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.posture != PostureWatchParty {
		return "", ErrNotParty
	}
	if !g.hasJoinCode || subtle.ConstantTimeCompare(g.joinCodeHash[:], hash[:]) != 1 {
		return "", ErrInvalidJoinCode
	}
	if !r.now().Before(g.joinCodeExpiresAt) {
		r.clearGroupJoinCodeLocked(g)
		return "", ErrJoinCodeExpired
	}
	if canReveal != nil && !canReveal(g.content) {
		return "", ErrRevealDenied
	}

	delete(g.expiredHosts, m.SessionID)
	delete(g.invites, profile)
	member := m
	member.ProfileID = profile
	if _, rejoin := g.members[m.SessionID]; !rejoin {
		g.order = append(g.order, m.SessionID)
	}
	g.members[m.SessionID] = &member
	delete(r.formedAt, id)
	return id, nil
}

// clearGroupJoinCodeLocked removes g's active join code hash from r.joinCodes
// and zeroes g's code fields. Caller holds r.mu (write) then g.mu.
func (r *Registry) clearGroupJoinCodeLocked(g *Group) {
	if !g.hasJoinCode {
		return
	}
	if owner, ok := r.joinCodes[g.joinCodeHash]; ok && owner == g.ID {
		delete(r.joinCodes, g.joinCodeHash)
	}
	g.joinCodeHash = [32]byte{}
	g.hasJoinCode = false
	g.joinCodeExpiresAt = time.Time{}
}

func generateJoinCode() (string, error) {
	var raw [JoinCodeLength]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	var out [JoinCodeLength]byte
	for i, b := range raw {
		out[i] = joinCodeAlphabet[int(b)&0x1f]
	}
	return string(out[:]), nil
}
