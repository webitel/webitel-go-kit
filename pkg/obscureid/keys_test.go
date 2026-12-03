package obscureid_test

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webitel/webitel-go-kit/pkg/obscureid"
)

func b64(secret string) string { return base64.StdEncoding.EncodeToString([]byte(secret)) }

func TestNewKey_Validates(t *testing.T) {
	if _, err := obscureid.NewKey(0, []byte(secretA)); err == nil {
		t.Error("NewKey accepted key id 0")
	}
	short := "test-only-short-secret-31-bytes"[:31]
	if _, err := obscureid.NewKey(1, []byte(short)); err == nil {
		t.Errorf("NewKey accepted a %d-byte secret", len(short))
	}
	if _, err := obscureid.NewKey(1, []byte(secretA)[:obscureid.MinSecretSize]); err != nil {
		t.Errorf("NewKey rejected a %d-byte secret: %v", obscureid.MinSecretSize, err)
	}
}

func TestNewKey_CopiesSecret(t *testing.T) {
	secret := []byte(secretA)
	k, err := obscureid.NewKey(1, secret)
	if err != nil {
		t.Fatal(err)
	}
	want := mustEncode(t, codecA(t), obscureid.KindFile, 1, 100)
	copy(secret, secretB) // the caller reuses its buffer
	if got := mustEncode(t, newCodec(t, []obscureid.Key{k}), obscureid.KindFile, 1, 100); got != want {
		t.Fatalf("Encode = %q after the caller changed its buffer, want %q", got, want)
	}
}

// A key that ends up in a log line, an error or a JSON dump shows its ID only.
func TestKey_NeverPrintsSecret(t *testing.T) {
	k := newKey(t, 3, secretA)
	holder := struct {
		Keys []obscureid.Key
		Key  obscureid.Key
	}{[]obscureid.Key{k}, k}
	// fmt cannot call Key's methods through unexported fields.
	hidden := struct {
		keys []obscureid.Key
		key  obscureid.Key
	}{[]obscureid.Key{k}, k}

	var out []string
	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%o", "%b", "%c", "%U"} {
		out = append(out, fmt.Sprintf(format, k), fmt.Sprintf(format, holder), fmt.Sprintf(format, hidden))
	}
	js, err := json.Marshal(holder)
	if err != nil {
		t.Fatal(err)
	}
	out = append(out, string(js))
	var logs bytes.Buffer
	slog.New(slog.NewTextHandler(&logs, nil)).Info("keys", "key", k, "holder", holder, "hidden", hidden)
	slog.New(slog.NewJSONHandler(&logs, nil)).Info("keys", "key", k, "holder", holder, "hidden", hidden)
	out = append(out, logs.String())

	for _, s := range out {
		if strings.Contains(s, secretA) || strings.Contains(s, b64(secretA)) || strings.Contains(s, "116 101 115 116") || strings.Contains(s, hex.EncodeToString([]byte(secretA))[:16]) {
			t.Errorf("secret printed: %s", s)
		}
	}
	if got := k.String(); got != "[3]<redacted>" {
		t.Errorf("String = %q", got)
	}
}

func TestParseKeys(t *testing.T) {
	a, b := b64(secretA), b64(secretB)
	cases := []struct {
		name string
		spec string
		ids  []uint16 // nil: error expected
	}{
		{"single", "1:" + a, []uint16{1}},
		{"primary first", "2:" + b + ",1:" + a, []uint16{2, 1}},
		{"newlines and spaces", "\n 2:" + b + "\n\t1:" + a + " \r\n", []uint16{2, 1}},
		{"max id", "65535:" + a, []uint16{65535}},
		{"empty", "", nil},
		{"only separators", " ,\n", nil},
		{"no colon", a, nil},
		{"zero id", "0:" + a, nil},
		{"id too large", "65536:" + a, nil},
		{"id not a number", "x:" + a, nil},
		{"negative id", "-1:" + a, nil},
		{"url-safe base64", "1:" + base64.URLEncoding.EncodeToString([]byte("test-only->>>>>>>>>>>>>>>>>>>>>>>>>")), nil},
		{"not base64", "1:" + secretA, nil},
		{"short secret", "1:" + b64("test-only-short-secret-31-bytes"[:31]), nil},
		{"duplicate id", "1:" + a + ",1:" + b, nil},
		{"wrapped secret", "1:" + a[:20] + "\n" + a[20:], nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			keys, err := obscureid.ParseKeys(tc.spec)
			if tc.ids == nil {
				if err == nil {
					t.Fatalf("ParseKeys = %v, want error", keys)
				}
				if strings.Contains(err.Error(), secretA) || strings.Contains(err.Error(), a) {
					t.Fatalf("error contains the secret: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseKeys: %v", err)
			}
			if len(keys) != len(tc.ids) {
				t.Fatalf("ParseKeys = %v, want ids %v", keys, tc.ids)
			}
			for i, k := range keys {
				if k.ID() != tc.ids[i] {
					t.Fatalf("ParseKeys = %v, want ids %v", keys, tc.ids)
				}
			}
		})
	}
}

// A parsed key seals exactly like the same secret passed to NewKey.
func TestParseKeys_SameAsNewKey(t *testing.T) {
	keys, err := obscureid.ParseKeys("1:" + b64(secretA))
	if err != nil {
		t.Fatal(err)
	}
	got := mustEncode(t, newCodec(t, keys), obscureid.KindFile, 1, 100)
	if want := mustEncode(t, codecA(t), obscureid.KindFile, 1, 100); got != want {
		t.Fatalf("Encode = %q, want %q", got, want)
	}
}

func TestFromEnv(t *testing.T) {
	want := mustEncode(t, codecA(t), obscureid.KindFile, 1, 100)
	spec := "1:" + b64(secretA)

	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	goodFile := write("test-only-keys", spec+"\n")
	badFile := write("test-only-bad-keys", "1:not-base64")
	bigFile := write("test-only-big-keys", spec+strings.Repeat(" ", 64<<10))

	cases := []struct {
		name   string
		inline string
		file   string
		ok     bool
	}{
		{"inline", spec, "", true},
		{"file", "", goodFile, true},
		{"both", spec, goodFile, false},
		{"neither", "", "", false},
		{"missing file", "", filepath.Join(dir, "missing"), false},
		{"bad file", "", badFile, false},
		{"file too large", "", bigFile, false},
		{"bad inline", "1:" + secretA, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(obscureid.EnvKeys, tc.inline)
			t.Setenv(obscureid.EnvKeysFile, tc.file)
			c, err := obscureid.FromEnv()
			if !tc.ok {
				if err == nil {
					t.Fatal("FromEnv succeeded, want error")
				}
				if strings.Contains(err.Error(), secretA) {
					t.Fatalf("error contains the secret: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("FromEnv: %v", err)
			}
			if got := mustEncode(t, c, obscureid.KindFile, 1, 100); got != want {
				t.Fatalf("Encode = %q, want %q", got, want)
			}
		})
	}
}

func TestFromEnv_PassesOptions(t *testing.T) {
	t.Setenv(obscureid.EnvKeys, "1:"+b64(secretA))
	t.Setenv(obscureid.EnvKeysFile, "")
	c, err := obscureid.FromEnv(obscureid.WithLegacyDecimal(nil))
	if err != nil {
		t.Fatal(err)
	}
	if id, err := c.Decode(obscureid.KindFile, 1, "42"); err != nil || id != 42 {
		t.Fatalf("Decode(\"42\") = %d, %v; want the legacy option applied", id, err)
	}
}
