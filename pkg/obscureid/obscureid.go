// Package obscureid converts sequential integer IDs into opaque public IDs.
//
// A public ID is the AES encryption of (kind, domain ID, ID) under a secret
// key. It cannot be guessed or derived from a neighbouring ID without the key,
// it is bound to the entity kind and to the tenant (domain), and it is
// deterministic: the same row gets the same public ID for as long as the
// primary key is unchanged. Databases, internal RPCs and events keep the
// integer IDs; services convert only at the edge of their public API.
//
// Public ID layout (24 characters, URL-safe base64 without padding, all
// integers big-endian):
//
//	base64url( kid uint16 || AES-128( kind uint16 || 0x0000 || domain uint32 || id uint64 ) )
//
// The AES key is derived from the secret with HKDF-SHA256 under the package's
// own info string followed by the key ID, so a secret reused under two key IDs
// still gives two unrelated keys (and one ID per row). A [Codec] is immutable:
// keys are fixed when it is built, and a key change takes effect when the
// service builds a new Codec (restart).
package obscureid

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	// hkdfInfo binds the derived AES key to this format; the key ID is
	// appended to it. Changing it changes every public ID.
	hkdfInfo = "webitel.obscureid.v1.aes128"

	kidSize   = 2
	blockSize = aes.BlockSize              // 16
	rawSize   = kidSize + blockSize        // 18
	idLen     = rawSize / 3 * 4            // 24: 18 bytes encode without padding
	maxDigits = len("9223372036854775807") // longest positive int64
)

var encoding = base64.RawURLEncoding

// ErrInvalid reports a public ID that does not decode to an entity of the
// requested kind and domain: empty, malformed, made up without the key, issued
// for another kind or tenant, or sealed with a key the codec does not have.
// Handlers should answer it exactly like a missing row (NotFound), so a caller
// cannot tell a made-up ID from a deleted one.
var ErrInvalid = errors.New("obscureid: invalid identifier")

// Reasons behind some [ErrInvalid] results, for logs and metrics only. A
// decode error matches its reason and ErrInvalid with errors.Is, and its text
// is always ErrInvalid's, so passing err.Error() to a client reveals nothing.
// Compare with errors.Is, never ==: no decode error is the ErrInvalid value
// itself, whatever the reason, so == cannot tell reasons apart either.
var (
	// ErrUnknownKey: the ID names a key the codec does not have. Any random
	// 24-character input usually does too, so this alone does not show a
	// missed rotation; compare [Codec.Fingerprint] across hosts for that.
	ErrUnknownKey = errors.New("obscureid: unknown key")
	// ErrMismatch: a genuine ID of another kind or tenant.
	ErrMismatch = errors.New("obscureid: kind or domain mismatch")
)

// invalidError is an [ErrInvalid] with a reason that only errors.Is sees.
type invalidError struct{ reason error }

func (e *invalidError) Error() string { return ErrInvalid.Error() }

func (e *invalidError) Is(target error) bool {
	return target == ErrInvalid || (e.reason != nil && target == e.reason)
}

var (
	errMalformed  = &invalidError{}
	errUnknownKey = &invalidError{reason: ErrUnknownKey}
	errMismatch   = &invalidError{reason: ErrMismatch}
)

// fingerprintLabel is encrypted to fingerprint a key. Its bytes 2..3 are not
// zero, so it is never the plaintext of an ID.
var fingerprintLabel = [blockSize]byte{'o', 'b', 's', 'c', 'u', 'r', 'e', 'i', 'd', '.', 'f', 'p', 'r', 'i', 'n', 't'}

// Codec encodes and decodes public IDs. It is immutable and safe for
// concurrent use; build one at startup and share it.
type Codec struct {
	primary     uint16
	blocks      map[uint16]cipher.Block
	fingerprint string // every key, in configured order

	legacy bool
	// onLegacy, if set, is told about every legacy decimal ID accepted.
	onLegacy func(kind Kind, domainID int64)
}

// Option configures a [Codec].
type Option func(*Codec)

// WithLegacyDecimal makes Decode also accept a plain decimal ID ("42"), for a
// transition period while clients still send IDs they stored before the
// switch. Such input is not checked against kind or domain and keeps the old
// IDs enumerable, so enable it only temporarily and per API. observe, if not
// nil, is called for every legacy ID accepted (count it to see when the
// transition can end). It runs on the goroutine that called Decode, so it is
// called concurrently: it must be safe for concurrent use and must not block.
func WithLegacyDecimal(observe func(kind Kind, domainID int64)) Option {
	return func(c *Codec) {
		c.legacy = true
		c.onLegacy = observe
	}
}

// New returns a Codec over keys. The first key is the primary: Encode uses it.
// Every key decodes, so after a rotation IDs sealed with an earlier key keep
// working for as long as that key stays in the list. Every service that
// exchanges public IDs must use the same keys.
func New(keys []Key, opts ...Option) (*Codec, error) {
	if len(keys) == 0 {
		return nil, errors.New("obscureid: no keys")
	}
	c := &Codec{
		primary: keys[0].id,
		blocks:  make(map[uint16]cipher.Block, len(keys)),
	}
	fps := make([]string, 0, len(keys))
	for _, key := range keys {
		if err := key.validate(); err != nil {
			return nil, err
		}
		if _, dup := c.blocks[key.id]; dup {
			return nil, fmt.Errorf("obscureid: duplicate key id %d", key.id)
		}
		block, err := deriveBlock(key.id, key.secret())
		if err != nil {
			return nil, fmt.Errorf("obscureid: key %d: %w", key.id, err)
		}
		c.blocks[key.id] = block
		var fp [blockSize]byte
		block.Encrypt(fp[:], fingerprintLabel[:])
		fps = append(fps, strconv.Itoa(int(key.id))+":"+hex.EncodeToString(fp[:4]))
	}
	c.fingerprint = strings.Join(fps, ",")

	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c, nil
}

// Encode returns the public ID of the entity id of the given kind that belongs
// to domain domainID. Always pass the row's own domain, not the caller's: an
// admin reading another tenant's row must see the same ID as that tenant. A
// zero id means "no entity" and encodes to "" without error, so optional
// references map naturally. Use domainID 0 only for entities that do not
// belong to a tenant. An error means invalid input, a server fault.
func (c *Codec) Encode(kind Kind, domainID, id int64) (string, error) {
	// Kind and domain are checked even for a zero id, so a mapper with a
	// wrong kind or domain fails on its first row, not on the first non-null
	// reference.
	switch {
	case kind == 0:
		return "", errors.New("obscureid: encode: zero kind")
	case domainID < 0 || domainID > math.MaxUint32:
		return "", fmt.Errorf("obscureid: encode: domain id %d out of range", domainID)
	case id < 0:
		return "", fmt.Errorf("obscureid: encode: negative id %d", id)
	case id == 0:
		return "", nil
	}

	var raw [rawSize]byte
	binary.BigEndian.PutUint16(raw[:kidSize], c.primary)
	plain := raw[kidSize:]
	binary.BigEndian.PutUint16(plain[0:2], uint16(kind))
	// plain[2:4] stays zero: redundancy checked on decode.
	binary.BigEndian.PutUint32(plain[4:8], uint32(domainID))
	binary.BigEndian.PutUint64(plain[8:16], uint64(id))
	c.blocks[c.primary].Encrypt(plain, plain)

	return encoding.EncodeToString(raw[:]), nil
}

// Decode returns the integer ID behind the public ID s, which must have been
// issued for kind in domain domainID (the tenant the request is scoped to).
// Every failure, including an empty s, matches [ErrInvalid]. Use
// [Codec.DecodeOptional] for references that may be absent.
func (c *Codec) Decode(kind Kind, domainID int64, s string) (int64, error) {
	if c.legacy && len(s) <= maxDigits {
		if id, ok := parseDecimal(s); ok {
			if c.onLegacy != nil {
				c.onLegacy(kind, domainID)
			}
			return id, nil
		}
	}
	gotKind, gotDomain, id, err := c.open(s)
	if err != nil {
		return 0, err
	}
	if gotKind != kind || int64(gotDomain) != domainID {
		return 0, errMismatch
	}
	return id, nil
}

// DecodeOptional is [Codec.Decode] for references that may be absent: an
// empty s decodes to 0 without error, mirroring Encode of a zero id. Never use
// it for a required ID — a 0 that reaches a query as "no filter" widens it.
func (c *Codec) DecodeOptional(kind Kind, domainID int64, s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	return c.Decode(kind, domainID, s)
}

// DecodeAnyDomain decodes a public ID issued for kind and returns the domain
// stored in it along with the integer ID, for code that is not scoped to a
// single tenant: an admin API that serves rows of several domains (check that
// the caller may access the returned domain), or resolving the tenant of an
// anonymous link before checking that link's own token.
//
// It grants no access: a public ID is deterministic, never expires, cannot be
// revoked per entity, and is seen by everyone who can list the entity. An
// endpoint that serves a row because DecodeAnyDomain succeeded turns every ID
// ever shown into a permanent public link; anonymous access needs its own
// expiring or revocable token (see pkg/presign) or a per-row sharing check.
//
// It also checks less than Decode: without the key a random string passes with
// probability about 2^-33 per attempt (Decode: 2^-65) and yields a random
// (domain, id) pair that practically never exists. Look the pair up like any
// client input and rate-limit such endpoints. Legacy decimal IDs are never
// accepted here, since they carry no domain.
func (c *Codec) DecodeAnyDomain(kind Kind, s string) (domainID, id int64, err error) {
	gotKind, gotDomain, id, err := c.open(s)
	if err != nil {
		return 0, 0, err
	}
	if gotKind != kind {
		return 0, 0, errMismatch
	}
	return int64(gotDomain), id, nil
}

// Fingerprint identifies the configured keys without revealing them, as
// "<key id>:<8 hex characters>" per key, primary first ("2:1a2b3c4d,1:…").
// Hosts that issue and accept the same IDs report the same string, so a host
// that missed a rotation step stands out. Log it at startup.
func (c *Codec) Fingerprint() string {
	return c.fingerprint
}

// open decrypts s and checks everything that does not depend on the caller.
func (c *Codec) open(s string) (kind Kind, domainID uint32, id int64, err error) {
	if len(s) != idLen {
		return 0, 0, 0, errMalformed
	}
	var raw [rawSize]byte
	if n, derr := encoding.Decode(raw[:], []byte(s)); derr != nil || n != rawSize {
		return 0, 0, 0, errMalformed
	}
	block, ok := c.blocks[binary.BigEndian.Uint16(raw[:kidSize])]
	if !ok {
		return 0, 0, 0, errUnknownKey
	}
	plain := raw[kidSize:]
	block.Decrypt(plain, plain)

	kind = Kind(binary.BigEndian.Uint16(plain[0:2]))
	pad := binary.BigEndian.Uint16(plain[2:4])
	domainID = binary.BigEndian.Uint32(plain[4:8])
	u := binary.BigEndian.Uint64(plain[8:16])
	if kind == 0 || pad != 0 || u == 0 || u > math.MaxInt64 {
		return 0, 0, 0, errMalformed
	}
	return kind, domainID, int64(u), nil
}

// deriveBlock derives the AES cipher of key id from its secret.
func deriveBlock(id uint16, secret []byte) (cipher.Block, error) {
	info := string(binary.BigEndian.AppendUint16([]byte(hkdfInfo), id))
	derived, err := hkdf.Key(sha256.New, secret, nil, info, 16)
	if err != nil {
		return nil, err
	}
	return aes.NewCipher(derived)
}

// parseDecimal accepts a canonical positive decimal int64 ("42", not "042" or "+42").
func parseDecimal(s string) (int64, bool) {
	if s == "" || s[0] < '1' || s[0] > '9' {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0
}
