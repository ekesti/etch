// Package keygencmd implements `etch keygen` for generating Ed25519 key pairs
// used to sign and verify Etch application updates.
package keygencmd

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"ekesti.dev/etch/internal/term"
)

const (
	// PrivateKeyFile is the filename for the generated Ed25519 private key.
	PrivateKeyFile = "etch-update.key"
	// PublicKeyFile is the filename for the generated Ed25519 public key.
	PublicKeyFile = "etch-update.pub"
)

// Options configures Ed25519 update key generation.
type Options struct {
	OutDir string
	Force  bool
}

// Result describes the generated key pair and output paths.
type Result struct {
	PrivateKeyPath string
	PublicKeyPath  string
	PublicKey      string
	KeyID          string
}

// DefaultDir returns the default directory for update keys.
func DefaultDir() string {
	configDir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(configDir) == "" {
		return "update-keys"
	}
	return filepath.Join(configDir, "etch", "update-keys")
}

// Generate creates a new Ed25519 key pair in opts.OutDir.
func Generate(opts Options) (Result, error) {
	outDir := strings.TrimSpace(opts.OutDir)
	if outDir == "" {
		outDir = DefaultDir()
	}
	secretPath := filepath.Join(outDir, PrivateKeyFile)
	publicPath := filepath.Join(outDir, PublicKeyFile)

	if !opts.Force && (pathExists(secretPath) || pathExists(publicPath)) {
		return Result{}, fmt.Errorf("%s already holds keys; pass --force to replace them", outDir)
	}

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return Result{}, err
	}

	privText := base64.StdEncoding.EncodeToString(priv)
	pubText := base64.StdEncoding.EncodeToString(pub)

	if err := writeFileMode(secretPath, []byte(privText+"\n"), 0o600); err != nil {
		return Result{}, err
	}
	if err := writeFileMode(publicPath, []byte(pubText+"\n"), 0o644); err != nil {
		return Result{}, err
	}

	sum := sha256.Sum256(pub)
	return Result{
		PrivateKeyPath: secretPath,
		PublicKeyPath:  publicPath,
		PublicKey:      pubText,
		KeyID:          hex.EncodeToString(sum[:8]),
	}, nil
}

// WriteSummary writes a human-readable summary and etch.json snippet to w.
func WriteSummary(w io.Writer, st term.Styler, res Result) {
	cols := term.Columns(w)
	fmt.Fprintln(w, term.Line(cols, "  ", "      ", "  ", st.Title("Generated keys"), st.Dim("Key ID: ")+st.Accent(res.KeyID)))
	fmt.Fprintln(w, term.Line(cols, "      ", "        ", "  ", st.Dim("Private (0600)"), st.Bold(res.PrivateKeyPath)))
	fmt.Fprintln(w, term.Line(cols, "      ", "        ", "  ", st.Dim("Public  (0644)"), st.Bold(res.PublicKeyPath)))
	fmt.Fprintf(w, "\n      Add to %s:\n\n", st.Bold("etch.json"))
	fmt.Fprintf(w, `      "updates": {
        "publicKey": %q,
        "feedUrl": "https://updates.example.com/app",
        "url": "https://dl.example.com/app"
      }
`, res.PublicKey)
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func writeFileMode(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if err := f.Chmod(perm); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
