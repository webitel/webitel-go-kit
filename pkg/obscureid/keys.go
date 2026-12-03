package obscureid

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
)

// MinSecretSize is the least key secret accepted, in bytes. Any ID a client
// holds lets it test guessed keys offline, so the secret must be random bytes,
// not a memorable phrase.
const MinSecretSize = 32

// Environment variables read by [FromEnv].
const (
	// EnvKeys holds the keys inline, in the [ParseKeys] format.
	EnvKeys = "OBSCUREID_KEYS"
	// EnvKeysFile names a file that holds the keys, in the [ParseKeys] format
	// (e.g. a mounted secret).
	EnvKeysFile = "OBSCUREID_KEYS_FILE"
)

// maxKeysFile bounds what FromEnv reads from EnvKeysFile.
const maxKeysFile = 64 << 10

// Key is a secret used to seal public IDs, identified by an ID that is stored
// in every public ID it seals. Its secret is never printed: fmt value verbs
// (%v, %s, %d, %x, …) and slog show only the ID ("[2]<redacted>"), and JSON
// shows nothing ("{}"). Where fmt does not call Key's methods (%p, %T, or a
// Key inside another struct's unexported field), it shows at most the ID and
// a function address, never the secret.
type Key struct {
	id uint16
	// secret returns the secret. A closure, because fmt and reflection print
	// a func as an address and cannot reach what it captures, whatever the
	// verb; a slice or pointer field would be printed in full.
	secret func() []byte
}

// NewKey returns a key with the given ID (1..65535) and secret (at least
// [MinSecretSize] random bytes). The secret is copied.
func NewKey(id uint16, secret []byte) (Key, error) {
	b := bytes.Clone(secret)
	k := Key{id: id, secret: func() []byte { return b }}
	if err := k.validate(); err != nil {
		return Key{}, err
	}
	return k, nil
}

// ID returns the key ID.
func (k Key) ID() uint16 { return k.id }

// String returns the key ID only.
func (k Key) String() string { return "[" + strconv.Itoa(int(k.id)) + "]<redacted>" }

// GoString returns the key ID only.
func (k Key) GoString() string { return k.String() }

// Format prints the key ID only, whatever the verb (%d of the struct would
// otherwise print the secret's bytes).
func (k Key) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, k.String()) }

// LogValue logs the key ID only.
func (k Key) LogValue() slog.Value { return slog.StringValue(k.String()) }

func (k Key) validate() error {
	switch {
	case k.id == 0:
		return errors.New("obscureid: key id must be 1..65535")
	case k.secret == nil || len(k.secret()) < MinSecretSize:
		n := 0
		if k.secret != nil {
			n = len(k.secret())
		}
		return fmt.Errorf("obscureid: key %d: secret has %d bytes, want at least %d random bytes", k.id, n, MinSecretSize)
	}
	return nil
}

// ParseKeys parses keys written as "<id>:<base64 secret>" entries separated by
// commas or whitespace, primary key first:
//
//	2:<base64 of 32+ random bytes>,1:<base64 of 32+ random bytes>
//
// The secret is standard base64 on one line (what `openssl rand -base64 32`
// prints; longer openssl output wraps and must be joined). Error messages
// never contain a secret.
func ParseKeys(s string) ([]Key, error) {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	if len(fields) == 0 {
		return nil, errors.New("obscureid: no keys")
	}
	keys := make([]Key, 0, len(fields))
	seen := make(map[uint16]bool, len(fields))
	for i, field := range fields {
		idText, secretText, ok := strings.Cut(field, ":")
		if !ok {
			return nil, fmt.Errorf("obscureid: entry #%d: want <id>:<base64 secret>, each secret on one line", i+1)
		}
		id, err := strconv.ParseUint(idText, 10, 16)
		if err != nil || id == 0 {
			return nil, fmt.Errorf("obscureid: key #%d: id must be 1..65535", i+1)
		}
		secret, err := base64.StdEncoding.DecodeString(secretText)
		if err != nil {
			return nil, fmt.Errorf("obscureid: key %d: secret is not standard base64", id)
		}
		key, err := NewKey(uint16(id), secret)
		if err != nil {
			return nil, err
		}
		if seen[key.id] {
			return nil, fmt.Errorf("obscureid: duplicate key id %d", key.id)
		}
		seen[key.id] = true
		keys = append(keys, key)
	}
	return keys, nil
}

// FromEnv builds a Codec from the keys in [EnvKeys] or, when that is empty, in
// the file named by [EnvKeysFile]. Setting both is an error. Call it once at
// startup and share the result.
func FromEnv(opts ...Option) (*Codec, error) {
	inline, file := os.Getenv(EnvKeys), os.Getenv(EnvKeysFile)
	var spec string
	switch {
	case inline != "" && file != "":
		return nil, fmt.Errorf("obscureid: both %s and %s are set", EnvKeys, EnvKeysFile)
	case inline != "":
		spec = inline
	case file != "":
		data, err := readKeysFile(file)
		if err != nil {
			return nil, fmt.Errorf("obscureid: %s: %w", EnvKeysFile, err)
		}
		spec = string(data)
	default:
		return nil, fmt.Errorf("obscureid: neither %s nor %s is set", EnvKeys, EnvKeysFile)
	}
	keys, err := ParseKeys(spec)
	if err != nil {
		return nil, err
	}
	return New(keys, opts...)
}

func readKeysFile(name string) ([]byte, error) {
	f, err := os.Open(name) // #nosec G304 G703 -- the operator chooses this file via OBSCUREID_KEYS_FILE
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only: a close error loses nothing
	data, err := io.ReadAll(io.LimitReader(f, maxKeysFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxKeysFile {
		return nil, fmt.Errorf("file larger than %d bytes", maxKeysFile)
	}
	return data, nil
}
