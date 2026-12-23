package signcmd

import (
	"bytes"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// NotarizeOptions configures `etch notarize`.
type NotarizeOptions struct {
	Artifact        string
	Key             string // path, raw PEM, or base64 .p8 ($ETCH_APPLE_API_KEY)
	KeyID           string // App Store Connect API Key ID ($ETCH_APPLE_API_KEY_ID)
	Issuer          string // App Store Connect Issuer UUID ($ETCH_APPLE_API_ISSUER)
	AppleID         string // $ETCH_APPLE_ID
	AppPassword     string // $ETCH_APPLE_APP_PASSWORD
	TeamID          string // $ETCH_APPLE_TEAM_ID
	KeychainProfile string // $ETCH_APPLE_KEYCHAIN_PROFILE
	Keychain        string // $ETCH_APPLE_KEYCHAIN
	NoStaple        bool
}

type notaryResult struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// RunNotarize executes `etch notarize`.
func RunNotarize(args []string) int {
	fs := flag.NewFlagSet("notarize", flag.ContinueOnError)
	key := fs.String("key", "", "App Store Connect API key path, PEM, or base64 (default $ETCH_APPLE_API_KEY)")
	keyID := fs.String("key-id", "", "App Store Connect API key ID (default $ETCH_APPLE_API_KEY_ID)")
	issuer := fs.String("issuer", "", "App Store Connect issuer UUID (default $ETCH_APPLE_API_ISSUER)")
	appleID := fs.String("apple-id", "", "Apple ID email (default $ETCH_APPLE_ID)")
	appPass := fs.String("app-password", "", "app-specific password (default $ETCH_APPLE_APP_PASSWORD)")
	teamID := fs.String("team-id", "", "Apple Developer Team ID (default $ETCH_APPLE_TEAM_ID)")
	profile := fs.String("keychain-profile", "", "notarytool keychain profile (default $ETCH_APPLE_KEYCHAIN_PROFILE)")
	keychain := fs.String("keychain", "", "keychain path for --keychain-profile (default $ETCH_APPLE_KEYCHAIN)")
	noStaple := fs.Bool("no-staple", false, "skip xcrun stapler staple after Accepted verdict")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "etch notarize: missing artifact path (usage: etch notarize [flags] <.app|.dmg|.pkg|.zip>)")
		return 2
	}
	opts := NotarizeOptions{
		Artifact:        fsFlagArg(fs, 0),
		Key:             *key,
		KeyID:           *keyID,
		Issuer:          *issuer,
		AppleID:         *appleID,
		AppPassword:     *appPass,
		TeamID:          *teamID,
		KeychainProfile: *profile,
		Keychain:        *keychain,
		NoStaple:        *noStaple,
	}
	if err := Notarize(opts); err != nil {
		fmt.Fprintf(os.Stderr, "etch notarize: %v\n", err)
		return 1
	}
	fmt.Printf("notarized %s\n", opts.Artifact)
	return 0
}

func fsFlagArg(fs *flag.FlagSet, i int) string { return fs.Arg(i) }

// Notarize submits a macOS artifact (.app, .dmg, .pkg, or .zip) to Apple's
// notary service, fetches diagnostic logs on rejection, and staples the ticket.
func Notarize(opts NotarizeOptions) error {
	if runtime.GOOS != "darwin" {
		return errors.New("Apple notarization requires macOS with Xcode xcrun notarytool")
	}
	if strings.TrimSpace(opts.Artifact) == "" {
		return errors.New("artifact path must not be empty")
	}
	opts.Artifact = filepath.Clean(strings.TrimSpace(opts.Artifact))
	if _, err := os.Stat(opts.Artifact); err != nil {
		return err
	}

	authArgs, cleanup, err := resolveNotaryAuthArgs(opts)
	if err != nil {
		return err
	}
	defer cleanup()

	submitFile := opts.Artifact
	if strings.HasSuffix(strings.ToLower(opts.Artifact), ".app") {
		tmp, err := os.MkdirTemp("", "etch-notarize-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		zipPath := filepath.Join(tmp, strings.TrimSuffix(filepath.Base(opts.Artifact), ".app")+".zip")
		if out, err := exec.Command("ditto", "-c", "-k", "--keepParent", opts.Artifact, zipPath).CombinedOutput(); err != nil {
			return fmt.Errorf("ditto zip %s: %w\n%s", opts.Artifact, err, strings.TrimSpace(string(out)))
		}
		submitFile = zipPath
	}

	submitArgs := append([]string{"notarytool", "submit", submitFile}, authArgs...)
	submitArgs = append(submitArgs, "--wait", "--output-format", "json")
	cmd := exec.Command("xcrun", submitArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	submitErr := cmd.Run()
	res, ok := parseNotaryResult(stdout.Bytes())
	if !ok {
		res, _ = parseNotaryResult(stderr.Bytes())
	}

	if submitErr != nil || res.Status != "Accepted" {
		msg := fmt.Sprintf("notarization failed (%s)", strings.TrimSpace(res.Status+" "+res.Message))
		if submitErr != nil && res.Status == "" {
			msg = fmt.Sprintf("notarization failed: %v", submitErr)
		}
		if res.ID != "" {
			logArgs := append([]string{"notarytool", "log", res.ID}, authArgs...)
			if logOut, lerr := exec.Command("xcrun", logArgs...).CombinedOutput(); lerr == nil && len(logOut) > 0 {
				return fmt.Errorf("%s\nnotary log (%s):\n%s", msg, res.ID, strings.TrimSpace(string(logOut)))
			}
			msg += fmt.Sprintf(" (id=%s)", res.ID)
		}
		diag := strings.TrimSpace(stdout.String() + "\n" + stderr.String())
		return fmt.Errorf("%s\n%s", msg, diag)
	}

	if !opts.NoStaple && !strings.HasSuffix(strings.ToLower(opts.Artifact), ".zip") {
		if out, err := exec.Command("xcrun", "stapler", "staple", opts.Artifact).CombinedOutput(); err != nil {
			return fmt.Errorf("stapler staple %s: %w\n%s", opts.Artifact, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func resolveNotaryAuthArgs(opts NotarizeOptions) (args []string, cleanup func(), err error) {
	cleanup = func() {}
	key := firstNonEmpty(opts.Key, os.Getenv("ETCH_APPLE_API_KEY"))
	keyID := firstNonEmpty(opts.KeyID, os.Getenv("ETCH_APPLE_API_KEY_ID"))
	issuer := firstNonEmpty(opts.Issuer, os.Getenv("ETCH_APPLE_API_ISSUER"))
	if key != "" && keyID != "" {
		keyPath, tmpCleanup, kerr := materializePrivateKey(key)
		if kerr != nil {
			return nil, cleanup, kerr
		}
		args = []string{"--key", keyPath, "--key-id", keyID}
		if issuer != "" {
			args = append(args, "--issuer", issuer)
		}
		return args, tmpCleanup, nil
	}

	appleID := firstNonEmpty(opts.AppleID, os.Getenv("ETCH_APPLE_ID"))
	appPass := firstNonEmpty(opts.AppPassword, os.Getenv("ETCH_APPLE_APP_PASSWORD"))
	teamID := firstNonEmpty(opts.TeamID, os.Getenv("ETCH_APPLE_TEAM_ID"))
	if appleID != "" && appPass != "" && teamID != "" {
		return []string{"--apple-id", appleID, "--password", appPass, "--team-id", teamID}, cleanup, nil
	}

	profile := firstNonEmpty(opts.KeychainProfile, os.Getenv("ETCH_APPLE_KEYCHAIN_PROFILE"))
	keychain := firstNonEmpty(opts.Keychain, os.Getenv("ETCH_APPLE_KEYCHAIN"))
	if profile != "" {
		args = []string{"--keychain-profile", profile}
		if keychain != "" {
			args = append(args, "--keychain", keychain)
		}
		return args, cleanup, nil
	}

	return nil, cleanup, errors.New("notarization credentials missing: set ETCH_APPLE_API_KEY + ETCH_APPLE_API_KEY_ID (+ ETCH_APPLE_API_ISSUER), or ETCH_APPLE_ID + ETCH_APPLE_APP_PASSWORD + ETCH_APPLE_TEAM_ID, or --keychain-profile")
}

func materializePrivateKey(val string) (path string, cleanup func(), err error) {
	cleanup = func() {}
	trimmed := strings.TrimSpace(val)
	if !strings.Contains(trimmed, "BEGIN PRIVATE KEY") {
		if st, serr := os.Stat(trimmed); serr == nil && !st.IsDir() {
			return trimmed, cleanup, nil
		}
	}

	var pemData []byte
	if strings.Contains(trimmed, "BEGIN PRIVATE KEY") {
		pemData = []byte(trimmed + "\n")
	} else {
		decoded, derr := base64.StdEncoding.DecodeString(trimmed)
		if derr != nil {
			return "", cleanup, fmt.Errorf("notarization key is neither an existing .p8 file, PEM content, nor valid base64: %w", derr)
		}
		pemData = decoded
	}

	f, err := os.CreateTemp("", "etch-authkey-*.p8")
	if err != nil {
		return "", cleanup, err
	}
	tmpPath := f.Name()
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		_ = os.Remove(tmpPath)
		return "", cleanup, err
	}
	if _, err := f.Write(pemData); err != nil {
		f.Close()
		_ = os.Remove(tmpPath)
		return "", cleanup, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", cleanup, err
	}
	return tmpPath, func() { _ = os.Remove(tmpPath) }, nil
}

func parseNotaryResult(out []byte) (notaryResult, bool) {
	var best notaryResult
	var found bool
	for pos := 0; pos < len(out); {
		rel := bytes.IndexByte(out[pos:], '{')
		if rel < 0 {
			break
		}
		start := pos + rel
		dec := jsontext.NewDecoder(bytes.NewReader(out[start:]))
		var res notaryResult
		if err := json.UnmarshalDecode(dec, &res); err == nil {
			if !found || res.Status != "" || res.ID != "" {
				best = res
				found = true
			}
			adv := int(dec.InputOffset())
			if adv > 0 {
				pos = start + adv
				continue
			}
		}
		pos = start + 1
	}
	return best, found
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
