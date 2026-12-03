package obscureid_test

import (
	"encoding/base64"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/webitel/webitel-go-kit/pkg/obscureid"
)

// Test-only key secrets, never used outside these tests.
const (
	secretA = "test-only-obscureid-key-alpha-0001"
	secretB = "test-only-obscureid-key-bravo-0002"
)

const kindQueue obscureid.Kind = 1000 // a kind no service uses, for cross-kind checks

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{24}$`)

func newKey(t testing.TB, id uint16, secret string) obscureid.Key {
	t.Helper()
	k, err := obscureid.NewKey(id, []byte(secret))
	if err != nil {
		t.Fatalf("NewKey: %v", err)
	}
	return k
}

func newCodec(t testing.TB, keys []obscureid.Key, opts ...obscureid.Option) *obscureid.Codec {
	t.Helper()
	c, err := obscureid.New(keys, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

// codecA and codecB are codecs with the single key 1 (secret A or B).
func codecA(t testing.TB, opts ...obscureid.Option) *obscureid.Codec {
	return newCodec(t, []obscureid.Key{newKey(t, 1, secretA)}, opts...)
}

func codecB(t testing.TB) *obscureid.Codec {
	return newCodec(t, []obscureid.Key{newKey(t, 1, secretB)})
}

func mustEncode(t testing.TB, c *obscureid.Codec, kind obscureid.Kind, domainID, id int64) string {
	t.Helper()
	s, err := c.Encode(kind, domainID, id)
	if err != nil {
		t.Fatalf("Encode(%d, %d, %d): %v", kind, domainID, id, err)
	}
	return s
}

func decodeErr(c *obscureid.Codec, kind obscureid.Kind, domainID int64, s string) error {
	_, err := c.Decode(kind, domainID, s)
	return err
}

func TestRoundTrip(t *testing.T) {
	c := codecA(t)
	cases := []struct {
		name     string
		kind     obscureid.Kind
		domainID int64
		id       int64
	}{
		{"first row", obscureid.KindFile, 1, 1},
		{"typical", obscureid.KindFile, 42, 1_000_123},
		{"max id", obscureid.KindFile, 1, math.MaxInt64},
		{"max domain", obscureid.KindFile, math.MaxUint32, 7},
		{"no tenant", obscureid.KindFile, 0, 7},
		{"max kind", math.MaxUint16, 1, 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := mustEncode(t, c, tc.kind, tc.domainID, tc.id)
			if !idPattern.MatchString(s) {
				t.Fatalf("Encode = %q, want 24 URL-safe characters", s)
			}
			got, err := c.Decode(tc.kind, tc.domainID, s)
			if err != nil || got != tc.id {
				t.Fatalf("Decode(%q) = %d, %v; want %d", s, got, err, tc.id)
			}
		})
	}
}

func TestEncode_DeterministicAndUnrelated(t *testing.T) {
	c := codecA(t)
	a1 := mustEncode(t, c, obscureid.KindFile, 1, 100)
	if a2 := mustEncode(t, codecA(t), obscureid.KindFile, 1, 100); a1 != a2 {
		t.Fatalf("same entity, same key: %q != %q", a1, a2)
	}
	// Neighbouring IDs, kinds and tenants must not share any 4-byte run of the
	// encrypted block (a related plaintext gives an unrelated ciphertext).
	block := func(s string) []byte {
		raw, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil || len(raw) != 18 {
			t.Fatalf("decode %q: %v", s, err)
		}
		return raw[2:]
	}
	others := []string{
		mustEncode(t, c, obscureid.KindFile, 1, 101),
		mustEncode(t, c, obscureid.KindFile, 2, 100),
		mustEncode(t, c, kindQueue, 1, 100),
	}
	for _, o := range others {
		a, b := block(a1), block(o)
		for i := 0; i+4 <= len(a); i += 4 {
			if string(a[i:i+4]) == string(b[i:i+4]) {
				t.Errorf("%q and %q share encrypted bytes %d..%d", a1, o, i, i+4)
			}
		}
	}
}

// TestEncode_KnownVector pins the wire format: if it fails, every public ID
// already handed out would change. Never update the expected value to make it
// pass. The value was computed independently (HKDF-SHA256 + AES-128-ECB with
// Python and openssl).
func TestEncode_KnownVector(t *testing.T) {
	c := newCodec(t, []obscureid.Key{newKey(t, 7, secretA)})
	const want = "AAcuZgoA_O8PRfkfuYVoiYda"
	if got := mustEncode(t, c, obscureid.KindFile, 1, 1); got != want {
		t.Fatalf("Encode = %q, want %q", got, want)
	}
}

func TestZeroValues(t *testing.T) {
	c := codecA(t)
	if s, err := c.Encode(obscureid.KindFile, 1, 0); s != "" || err != nil {
		t.Errorf("Encode(id 0) = %q, %v; want \"\", nil", s, err)
	}
	// A required ID must never turn into 0 ("no filter" in many queries).
	if id, err := c.Decode(obscureid.KindFile, 1, ""); !errors.Is(err, obscureid.ErrInvalid) {
		t.Errorf("Decode(\"\") = %d, %v; want ErrInvalid", id, err)
	}
	if id, err := c.DecodeOptional(obscureid.KindFile, 1, ""); id != 0 || err != nil {
		t.Errorf("DecodeOptional(\"\") = %d, %v; want 0, nil", id, err)
	}
	s := mustEncode(t, c, obscureid.KindFile, 1, 100)
	if id, err := c.DecodeOptional(obscureid.KindFile, 1, s); id != 100 || err != nil {
		t.Errorf("DecodeOptional(valid) = %d, %v; want 100", id, err)
	}
	if id, err := c.DecodeOptional(obscureid.KindFile, 2, s); !errors.Is(err, obscureid.ErrInvalid) {
		t.Errorf("DecodeOptional(other domain) = %d, %v; want ErrInvalid", id, err)
	}
}

func TestEncode_RejectsInvalidInput(t *testing.T) {
	c := codecA(t)
	cases := []struct {
		name     string
		kind     obscureid.Kind
		domainID int64
		id       int64
	}{
		{"negative id", obscureid.KindFile, 1, -1},
		{"zero kind", 0, 1, 1},
		{"negative domain", obscureid.KindFile, -1, 1},
		{"domain above uint32", obscureid.KindFile, math.MaxUint32 + 1, 1},
		// A zero id still checks kind and domain, so a wrong mapper fails on
		// its first row, not on the first non-null reference.
		{"zero kind, zero id", 0, 1, 0},
		{"negative domain, zero id", obscureid.KindFile, -1, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := c.Encode(tc.kind, tc.domainID, tc.id)
			if err == nil {
				t.Fatalf("Encode = %q, want error", s)
			}
			if errors.Is(err, obscureid.ErrInvalid) {
				t.Fatalf("Encode error %v matches ErrInvalid; want a server error", err)
			}
		})
	}
}

func TestDecode_RejectsOtherKindOrDomain(t *testing.T) {
	c := codecA(t)
	s := mustEncode(t, c, obscureid.KindFile, 1, 100)
	cases := []struct {
		name     string
		kind     obscureid.Kind
		domainID int64
	}{
		{"other kind", kindQueue, 1},
		{"other domain", obscureid.KindFile, 2},
		{"no tenant", obscureid.KindFile, 0},
		{"domain beyond uint32 with same low bits", obscureid.KindFile, 1<<32 + 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if id, err := c.Decode(tc.kind, tc.domainID, s); !errors.Is(err, obscureid.ErrInvalid) {
				t.Fatalf("Decode = %d, %v; want ErrInvalid", id, err)
			}
		})
	}
}

func TestDecode_RejectsMalformed(t *testing.T) {
	c := codecA(t)
	valid := mustEncode(t, c, obscureid.KindFile, 1, 100)
	cases := map[string]string{
		"decimal":      "100",
		"short":        valid[:23],
		"long":         valid + "A",
		"padding":      valid[:22] + "==",
		"std alphabet": valid[:23] + "+",
		"non-ascii":    valid[:22] + "é",
		"quote-shape":  "' OR 1=1 --' OR 1=1 --xx",
	}
	for name, s := range cases {
		t.Run(name, func(t *testing.T) {
			if id, err := c.Decode(obscureid.KindFile, 1, s); !errors.Is(err, obscureid.ErrInvalid) {
				t.Fatalf("Decode(%q) = %d, %v; want ErrInvalid", s, id, err)
			}
		})
	}
}

// Every single-character change of a valid ID must be rejected: the key part
// then names an unknown key and the encrypted part decrypts to random bytes.
func TestDecode_RejectsEveryOneCharChange(t *testing.T) {
	c := codecA(t)
	valid := mustEncode(t, c, obscureid.KindFile, 1, 100)
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	for i := range len(valid) {
		for j := range len(alphabet) {
			if alphabet[j] == valid[i] {
				continue
			}
			s := valid[:i] + alphabet[j:j+1] + valid[i+1:]
			if id, err := c.Decode(obscureid.KindFile, 1, s); !errors.Is(err, obscureid.ErrInvalid) {
				t.Fatalf("Decode(%q) = %d, %v; want ErrInvalid", s, id, err)
			}
		}
	}
}

func TestDecode_RejectsOtherSecret(t *testing.T) {
	s := mustEncode(t, codecA(t), obscureid.KindFile, 1, 100)
	if id, err := codecB(t).Decode(obscureid.KindFile, 1, s); !errors.Is(err, obscureid.ErrInvalid) {
		t.Fatalf("Decode = %d, %v; want ErrInvalid", id, err)
	}
}

// Rotation in two phases: every host first gets the new key as a decode-only
// key, then the new key becomes the primary. IDs sealed with the old key keep
// decoding while it stays in the list.
func TestRotation(t *testing.T) {
	k1, k2 := newKey(t, 1, secretA), newKey(t, 2, secretB)
	before := newCodec(t, []obscureid.Key{k1})
	staged := newCodec(t, []obscureid.Key{k1, k2})
	promoted := newCodec(t, []obscureid.Key{k2, k1})

	old := mustEncode(t, before, obscureid.KindFile, 1, 100)
	if s := mustEncode(t, staged, obscureid.KindFile, 1, 100); s != old {
		t.Fatalf("staged codec encodes %q, want the unchanged %q", s, old)
	}
	if fp := staged.Fingerprint(); !strings.HasPrefix(fp, "1:") || !strings.Contains(fp, ",2:") {
		t.Fatalf("staged Fingerprint = %q, want primary 1 then 2", fp)
	}
	// A host that missed the staging step reports a different fingerprint.
	if before.Fingerprint() == staged.Fingerprint() {
		t.Fatal("staged and unstaged hosts report the same fingerprint")
	}

	cur := mustEncode(t, promoted, obscureid.KindFile, 1, 100)
	if cur == old {
		t.Fatal("promoted codec still encodes with the old key")
	}
	for name, c := range map[string]*obscureid.Codec{"staged": staged, "promoted": promoted} {
		for _, s := range []string{old, cur} {
			if id, err := c.Decode(obscureid.KindFile, 1, s); err != nil || id != 100 {
				t.Errorf("%s: Decode(%q) = %d, %v; want 100", name, s, id, err)
			}
		}
	}
	// A host that skipped the staging phase rejects new IDs until it has the key.
	if _, err := before.Decode(obscureid.KindFile, 1, cur); !errors.Is(err, obscureid.ErrUnknownKey) {
		t.Errorf("host without key 2: err = %v, want ErrUnknownKey", err)
	}
	// Dropping the old key invalidates IDs sealed with it.
	dropped := newCodec(t, []obscureid.Key{k2})
	if _, err := dropped.Decode(obscureid.KindFile, 1, old); !errors.Is(err, obscureid.ErrUnknownKey) {
		t.Errorf("old key dropped: err = %v, want ErrUnknownKey", err)
	}
}

// Whatever the reason, a decode error reads the same, so a handler that passes
// err.Error() to the client still reveals nothing.
func TestErrorText_SameForEveryReason(t *testing.T) {
	c := codecA(t)
	s := mustEncode(t, c, obscureid.KindFile, 1, 100)
	unknownKey := newCodec(t, []obscureid.Key{newKey(t, 2, secretA)})
	_, _, anyDomainErr := c.DecodeAnyDomain(kindQueue, s)
	errs := []error{
		decodeErr(c, obscureid.KindFile, 2, s),          // other tenant
		decodeErr(c, kindQueue, 1, s),                   // other kind
		decodeErr(unknownKey, obscureid.KindFile, 1, s), // unknown key
		decodeErr(c, obscureid.KindFile, 1, "nope"),     // malformed
		decodeErr(c, obscureid.KindFile, 1, ""),         // empty
		anyDomainErr,
	}
	for i, err := range errs {
		if err == nil || err.Error() != obscureid.ErrInvalid.Error() {
			t.Errorf("case %d: Error() = %v, want %q", i, err, obscureid.ErrInvalid.Error())
		}
		// == must not tell reasons apart either: it is false for all of them,
		// so a handler that compares with == fails on every invalid ID alike.
		if err == obscureid.ErrInvalid { //nolint:errorlint // what this test checks
			t.Errorf("case %d: err == ErrInvalid; want no reason to be the bare value", i)
		}
	}
}

func TestErrorReasons(t *testing.T) {
	c := codecA(t)
	s := mustEncode(t, c, obscureid.KindFile, 1, 100)
	unknownKey := newCodec(t, []obscureid.Key{newKey(t, 2, secretA)})

	cases := []struct {
		name string
		err  error
		want error
	}{
		{"other domain", decodeErr(c, obscureid.KindFile, 2, s), obscureid.ErrMismatch},
		{"other kind", decodeErr(c, kindQueue, 1, s), obscureid.ErrMismatch},
		{"unknown key", decodeErr(unknownKey, obscureid.KindFile, 1, s), obscureid.ErrUnknownKey},
		{"malformed", decodeErr(c, obscureid.KindFile, 1, "nope"), obscureid.ErrInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !errors.Is(tc.err, tc.want) || !errors.Is(tc.err, obscureid.ErrInvalid) {
				t.Fatalf("err = %v, want %v (and ErrInvalid)", tc.err, tc.want)
			}
		})
	}
	if _, _, err := c.DecodeAnyDomain(kindQueue, s); !errors.Is(err, obscureid.ErrMismatch) {
		t.Errorf("DecodeAnyDomain(other kind) err = %v, want ErrMismatch", err)
	}
	if err := decodeErr(c, obscureid.KindFile, 1, "nope"); errors.Is(err, obscureid.ErrMismatch) || errors.Is(err, obscureid.ErrUnknownKey) {
		t.Errorf("malformed input reported a specific reason: %v", err)
	}
}

func TestFingerprint(t *testing.T) {
	fp1, fp2, fpB := codecA(t).Fingerprint(), codecA(t).Fingerprint(), codecB(t).Fingerprint()
	if fp1 != fp2 || !regexp.MustCompile(`^1:[0-9a-f]{8}$`).MatchString(fp1) {
		t.Errorf("same key: %q vs %q; want equal, \"1:\" + 8 hex characters", fp1, fp2)
	}
	if fpB == fp1 {
		t.Errorf("different secret, same fingerprint %q", fp1)
	}
	k1, k2 := newKey(t, 1, secretA), newKey(t, 2, secretB)
	both := newCodec(t, []obscureid.Key{k2, k1}).Fingerprint()
	if !regexp.MustCompile(`^2:[0-9a-f]{8},1:[0-9a-f]{8}$`).MatchString(both) || !strings.HasSuffix(both, fp1) {
		t.Errorf("Fingerprint = %q, want key 2 then key 1 (%q)", both, fp1)
	}
	if strings.Contains(both, secretA) || strings.Contains(both, secretB) {
		t.Errorf("Fingerprint reveals a secret: %q", both)
	}
}

// TestFingerprint_KnownVector pins the fingerprint: hosts compare it across
// library versions, so a change would look like a key mismatch during an
// upgrade. The value was computed independently (Python + openssl).
func TestFingerprint_KnownVector(t *testing.T) {
	c := newCodec(t, []obscureid.Key{newKey(t, 7, secretA)})
	if got, want := c.Fingerprint(), "7:e16b7f55"; got != want {
		t.Fatalf("Fingerprint = %q, want %q", got, want)
	}
}

// The same secret under two key IDs gives two unrelated keys: a row still has
// exactly one public ID, and swapping the key ID of an ID does not decode.
func TestSameSecretUnderTwoKeyIDs(t *testing.T) {
	c := newCodec(t, []obscureid.Key{newKey(t, 1, secretA), newKey(t, 2, secretA)})
	s := mustEncode(t, c, obscureid.KindFile, 1, 100)
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	raw[1] = 2 // key ID 1 → 2, same encrypted block
	swapped := base64.RawURLEncoding.EncodeToString(raw)
	if id, err := c.Decode(obscureid.KindFile, 1, swapped); !errors.Is(err, obscureid.ErrInvalid) {
		t.Fatalf("Decode(swapped key ID) = %d, %v; want ErrInvalid", id, err)
	}
	other := mustEncode(t, newCodec(t, []obscureid.Key{newKey(t, 2, secretA)}), obscureid.KindFile, 1, 100)
	if other[3:] == s[3:] {
		t.Fatal("key IDs 1 and 2 with one secret seal the same block")
	}
}

func TestNew_SkipsNilOption(t *testing.T) {
	if _, err := obscureid.New([]obscureid.Key{newKey(t, 1, secretA)}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyDecimal(t *testing.T) {
	strict := codecA(t)
	var accepted []obscureid.Kind
	legacy := codecA(t, obscureid.WithLegacyDecimal(func(kind obscureid.Kind, domainID int64) {
		if domainID != 1 {
			t.Errorf("observer got domain %d, want 1", domainID)
		}
		accepted = append(accepted, kind)
	}))

	if id, err := strict.Decode(obscureid.KindFile, 1, "42"); !errors.Is(err, obscureid.ErrInvalid) {
		t.Fatalf("strict Decode(\"42\") = %d, %v; want ErrInvalid", id, err)
	}
	if id, err := legacy.Decode(obscureid.KindFile, 1, "42"); err != nil || id != 42 {
		t.Fatalf("legacy Decode(\"42\") = %d, %v; want 42", id, err)
	}
	if id, err := legacy.Decode(obscureid.KindFile, 1, strconv.FormatInt(math.MaxInt64, 10)); err != nil || id != math.MaxInt64 {
		t.Fatalf("legacy Decode(max) = %d, %v", id, err)
	}
	for _, s := range []string{"0", "042", "+42", "-1", "4 2", "9223372036854775808"} {
		if id, err := legacy.Decode(obscureid.KindFile, 1, s); !errors.Is(err, obscureid.ErrInvalid) {
			t.Errorf("legacy Decode(%q) = %d, %v; want ErrInvalid", s, id, err)
		}
	}
	if len(accepted) != 2 || accepted[0] != obscureid.KindFile {
		t.Errorf("observer saw %v, want 2 legacy accepts of KindFile", accepted)
	}
	// Opaque IDs keep their kind and domain checks in legacy mode.
	s := mustEncode(t, legacy, obscureid.KindFile, 1, 100)
	if id, err := legacy.Decode(obscureid.KindFile, 2, s); !errors.Is(err, obscureid.ErrInvalid) {
		t.Fatalf("legacy Decode(other domain) = %d, %v; want ErrInvalid", id, err)
	}
}

func TestDecodeAnyDomain(t *testing.T) {
	c := codecA(t, obscureid.WithLegacyDecimal(nil))
	s := mustEncode(t, c, obscureid.KindFile, 42, 100)

	domainID, id, err := c.DecodeAnyDomain(obscureid.KindFile, s)
	if err != nil || domainID != 42 || id != 100 {
		t.Fatalf("DecodeAnyDomain = %d, %d, %v; want 42, 100", domainID, id, err)
	}
	if _, _, err := c.DecodeAnyDomain(kindQueue, s); !errors.Is(err, obscureid.ErrInvalid) {
		t.Errorf("DecodeAnyDomain(other kind) err = %v, want ErrInvalid", err)
	}
	for _, in := range []string{"", "100"} { // no domain to trust in either
		if _, _, err := c.DecodeAnyDomain(obscureid.KindFile, in); !errors.Is(err, obscureid.ErrInvalid) {
			t.Errorf("DecodeAnyDomain(%q) err = %v, want ErrInvalid", in, err)
		}
	}
	unknown := newCodec(t, []obscureid.Key{newKey(t, 2, secretA)})
	if _, _, err := unknown.DecodeAnyDomain(obscureid.KindFile, s); !errors.Is(err, obscureid.ErrUnknownKey) {
		t.Errorf("DecodeAnyDomain(unknown key) err = %v, want ErrUnknownKey", err)
	}
}

func TestScope(t *testing.T) {
	c := codecA(t)
	ids := c.Scope(42)
	a := ids.Encode(obscureid.KindFile, 100)
	none := ids.Encode(obscureid.KindFile, 0)
	if err := ids.Err(); err != nil {
		t.Fatalf("Err = %v", err)
	}
	if want := mustEncode(t, c, obscureid.KindFile, 42, 100); a != want {
		t.Errorf("Scope.Encode = %q, want %q", a, want)
	}
	if none != "" {
		t.Errorf("Scope.Encode(0) = %q, want \"\"", none)
	}

	bad := c.Scope(-1)
	if v := bad.Encode(obscureid.KindFile, 100); v != "" {
		t.Errorf("Scope.Encode after error = %q, want \"\"", v)
	}
	first := bad.Err()
	if first == nil {
		t.Fatal("Err = nil after a failed Encode")
	}
	if v := bad.Encode(0, 100); v != "" || bad.Err() != first {
		t.Errorf("later Encode = %q, Err = %v; want \"\" and the first error kept", v, bad.Err())
	}
}

func TestNew_RejectsInvalidKeys(t *testing.T) {
	k1 := newKey(t, 1, secretA)
	cases := map[string][]obscureid.Key{
		"no keys":       nil,
		"zero key":      {{}},
		"zero after ok": {k1, {}},
		"duplicate id":  {k1, newKey(t, 1, secretB)},
	}
	for name, keys := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := obscureid.New(keys); err == nil {
				t.Fatal("New succeeded")
			}
		})
	}
}

func TestConcurrentUse(t *testing.T) {
	c := newCodec(t, []obscureid.Key{newKey(t, 2, secretB), newKey(t, 1, secretA)})
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			for i := range int64(500) {
				id := int64(w)*1000 + i + 1
				s, err := c.Encode(obscureid.KindFile, 1, id)
				if err != nil {
					t.Error(err)
					return
				}
				if got, err := c.Decode(obscureid.KindFile, 1, s); err != nil || got != id {
					t.Errorf("Decode(%q) = %d, %v; want %d", s, got, err, id)
					return
				}
			}
		})
	}
	wg.Wait()
}

func FuzzDecode(f *testing.F) {
	c := codecA(f)
	f.Add(mustEncode(f, c, obscureid.KindFile, 1, 100))
	f.Add("")
	f.Add("100")
	f.Add("AAAAAAAAAAAAAAAAAAAAAAAA")
	f.Fuzz(func(t *testing.T, s string) {
		id, err := c.Decode(obscureid.KindFile, 1, s)
		if err != nil {
			if !errors.Is(err, obscureid.ErrInvalid) {
				t.Fatalf("Decode(%q) err = %v, want ErrInvalid", s, err)
			}
			return
		}
		// Anything accepted must be the canonical ID of what it decoded to.
		if back := mustEncode(t, c, obscureid.KindFile, 1, id); back != s {
			t.Fatalf("Decode(%q) = %d, but Encode gives %q", s, id, back)
		}
	})
}

func BenchmarkEncode(b *testing.B) {
	c := codecA(b)
	var id int64
	for b.Loop() {
		id++
		if _, err := c.Encode(obscureid.KindFile, 1, id); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecode(b *testing.B) {
	c := codecA(b)
	s := mustEncode(b, c, obscureid.KindFile, 1, 100)
	for b.Loop() {
		if _, err := c.Decode(obscureid.KindFile, 1, s); err != nil {
			b.Fatal(err)
		}
	}
}
