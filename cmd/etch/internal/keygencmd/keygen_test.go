package keygencmd

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"ekesti.dev/etch/internal/term"
)

func TestGenerateCreatesValidEd25519Keypair(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "keys")

	res, err := Generate(Options{OutDir: dir})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if res.PrivateKeyPath != filepath.Join(dir, PrivateKeyFile) {
		t.Fatalf("PrivateKeyPath = %q", res.PrivateKeyPath)
	}
	if res.PublicKeyPath != filepath.Join(dir, PublicKeyFile) {
		t.Fatalf("PublicKeyPath = %q", res.PublicKeyPath)
	}
	if len(res.KeyID) != 16 {
		t.Fatalf("KeyID = %q, want 16 hex chars", res.KeyID)
	}

	privRaw, err := os.ReadFile(res.PrivateKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	pubRaw, err := os.ReadFile(res.PublicKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	privBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(privRaw)))
	if err != nil || len(privBytes) != ed25519.PrivateKeySize {
		t.Fatalf("invalid private key: len=%d err=%v", len(privBytes), err)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(pubRaw)))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		t.Fatalf("invalid public key: len=%d err=%v", len(pubBytes), err)
	}
	derived := ed25519.PrivateKey(privBytes).Public().(ed25519.PublicKey)
	if !bytes.Equal(derived, pubBytes) {
		t.Fatal("public key does not match private key")
	}

	if runtime.GOOS != "windows" {
		if st, err := os.Stat(res.PrivateKeyPath); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("private key mode = %o, want 0600 (err=%v)", st.Mode().Perm(), err)
		}
		if st, err := os.Stat(res.PublicKeyPath); err != nil || st.Mode().Perm() != 0o644 {
			t.Fatalf("public key mode = %o, want 0644 (err=%v)", st.Mode().Perm(), err)
		}
	}

	for _, st := range []term.Styler{{}, {Enabled: true}} {
		var buf bytes.Buffer
		WriteSummary(&buf, st, res)
		if bytes.Contains(buf.Bytes(), bytes.TrimSpace(privRaw)) {
			t.Fatal("summary exposed the private key")
		}
		for _, want := range []string{st.Title("Generated keys"), res.KeyID, res.PrivateKeyPath, res.PublicKeyPath, "etch.json", `"publicKey": "` + res.PublicKey + `"`} {
			if !strings.Contains(buf.String(), want) {
				t.Fatalf("summary missing %q:\n%s", want, buf.String())
			}
		}
	}

	// Refuses overwrite without Force.
	if _, err := Generate(Options{OutDir: dir}); err == nil {
		t.Fatal("expected error when keys already exist without Force")
	}

	// Force overwrites cleanly.
	res2, err := Generate(Options{OutDir: dir, Force: true})
	if err != nil {
		t.Fatalf("Generate with Force: %v", err)
	}
	if res2.PublicKey == res.PublicKey {
		t.Fatal("expected new keypair when Force=true")
	}
}
