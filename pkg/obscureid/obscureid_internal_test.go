package obscureid

import (
	"encoding/binary"
	"errors"
	"testing"
)

// seal encrypts an arbitrary plaintext block under key id, skipping Encode's
// input checks, to build well-sealed IDs that Encode never issues.
func seal(t *testing.T, c *Codec, id uint16, plain [blockSize]byte) string {
	t.Helper()
	block, ok := c.blocks[id]
	if !ok {
		t.Fatalf("no key %d", id)
	}
	var raw [rawSize]byte
	binary.BigEndian.PutUint16(raw[:kidSize], id)
	block.Encrypt(raw[kidSize:], plain[:])
	return encoding.EncodeToString(raw[:])
}

func plaintext(kind, pad uint16, domain uint32, id uint64) [blockSize]byte {
	var p [blockSize]byte
	binary.BigEndian.PutUint16(p[0:2], kind)
	binary.BigEndian.PutUint16(p[2:4], pad)
	binary.BigEndian.PutUint32(p[4:8], domain)
	binary.BigEndian.PutUint64(p[8:16], id)
	return p
}

// IDs correctly sealed with the key but holding a plaintext Encode never
// produces must be rejected by both Decode and DecodeAnyDomain.
func TestDecode_RejectsImpossiblePlaintexts(t *testing.T) {
	key, err := NewKey(1, []byte("test-only-obscureid-key-alpha-0001"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := New([]Key{key})
	if err != nil {
		t.Fatal(err)
	}
	if s := seal(t, c, 1, plaintext(uint16(KindFile), 0, 1, 100)); s != mustEncode(t, c, KindFile, 1, 100) {
		t.Fatal("seal does not match Encode")
	}
	cases := map[string][blockSize]byte{
		"zero kind":       plaintext(0, 0, 1, 100),
		"non-zero pad":    plaintext(uint16(KindFile), 1, 1, 100),
		"zero id":         plaintext(uint16(KindFile), 0, 1, 0),
		"id above int64":  plaintext(uint16(KindFile), 0, 1, 1<<63),
		"fingerprint key": fingerprintLabel,
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			s := seal(t, c, 1, p)
			if _, err := c.Decode(Kind(binary.BigEndian.Uint16(p[0:2])), 1, s); !errors.Is(err, ErrInvalid) {
				t.Errorf("Decode err = %v, want ErrInvalid", err)
			}
			if _, _, err := c.DecodeAnyDomain(Kind(binary.BigEndian.Uint16(p[0:2])), s); !errors.Is(err, ErrInvalid) {
				t.Errorf("DecodeAnyDomain err = %v, want ErrInvalid", err)
			}
		})
	}
}

func mustEncode(t *testing.T, c *Codec, kind Kind, domainID, id int64) string {
	t.Helper()
	s, err := c.Encode(kind, domainID, id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
