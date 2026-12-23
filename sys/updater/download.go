package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ekesti.dev/etch/internal/update"
)

type mirrorOpener func(ctx context.Context, url string, offset int64) (io.ReadCloser, bool, error)

// downloadMirrors downloads from urls into a resumable .part cache file under
// <CacheDir>/updates, rotating across mirrors and resuming via HTTP Range on
// transient stream failures, then verifies exact size and SHA-256 (and optional
// standalone artifact signature) before placing the verified file at dstPath.
func (c *Client) downloadMirrors(
	ctx context.Context,
	open mirrorOpener,
	urls []string,
	size int64,
	wantSHA256, wantSig string,
	ring update.Keyring,
	target, dstPath string,
	progress func(downloaded, total int64),
) error {
	if len(urls) == 0 {
		return errors.New("no download URLs")
	}
	if size <= 0 || size > update.MaxArchiveSize {
		return fmt.Errorf("invalid size %d", size)
	}
	if !update.ValidSHA256(wantSHA256) {
		return errors.New("invalid expected sha256")
	}
	if target == "" {
		target = "app"
	}
	partPath := filepath.Join(c.cacheDir(), fmt.Sprintf("%s-%s.part", target, wantSHA256[:min(16, len(wantSHA256))]))

	verifyPart := func() error {
		if _, err := verifyFileDigest(partPath, size, wantSHA256, wantSig, ring); err != nil {
			return err
		}
		if err := moveVerifiedFile(partPath, dstPath); err != nil {
			return err
		}
		if progress != nil {
			progress(size, size)
		}
		return nil
	}

	// Already completely downloaded from an earlier run?
	if info, err := os.Stat(partPath); err == nil && info.Size() == size {
		if err := verifyPart(); err == nil {
			return nil
		}
		_ = os.Remove(partPath)
	} else if err == nil && info.Size() > size {
		_ = os.Remove(partPath)
	}

	maxAttempts := max(len(urls)*2+1, 3)
	var lastErr error
	triedClean := make([]bool, len(urls))
	mirrorIdx := 0
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			wait := time.Duration(min(attempt, 3)) * 500 * time.Millisecond
			if mirrorRetryWait != nil {
				if !mirrorRetryWait(ctx, wait) {
					return ctx.Err()
				}
			}
		}
		u := urls[mirrorIdx%len(urls)]
		offset := int64(0)
		if info, err := os.Stat(partPath); err == nil && info.Size() > 0 && info.Size() < size {
			offset = info.Size()
		}

		attemptCtx, cancelAttempt := context.WithTimeout(ctx, httpAttemptTimeout)
		body, partial, err := open(attemptCtx, u, offset)
		if err != nil {
			cancelAttempt()
			lastErr = err
			if ctx.Err() != nil || errors.Is(err, errRedirect) {
				return err
			}
			if errors.Is(err, errRangeNotSatisfiable) {
				_ = os.Remove(partPath)
				if offset > 0 {
					continue
				}
			}
			if offset == 0 {
				triedClean[mirrorIdx%len(urls)] = true
			}
			mirrorIdx = nextUntriedMirror(triedClean, mirrorIdx)
			continue
		}

		flag := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		startOffset := int64(0)
		if offset > 0 && partial {
			flag = os.O_WRONLY | os.O_APPEND
			startOffset = offset
		}
		f, err := os.OpenFile(partPath, flag, 0o644)
		if err != nil {
			body.Close()
			cancelAttempt()
			return err
		}
		pr := &progressReader{r: io.LimitReader(body, size-startOffset+1), base: startOffset, total: size, fn: progress}
		n, copyErr := io.Copy(f, pr)
		closeErr := f.Close()
		body.Close()
		cancelAttempt()
		if copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			lastErr = fmt.Errorf("downloading: %w", copyErr)
			if ctx.Err() != nil {
				return lastErr
			}
			// If a fresh HTTP 200 connection timed out/stalled before sending
			// meaningful data, discard tiny prefix bytes so fallback mirrors
			// start cleanly from offset 0 without corrupting Range resume.
			if !partial && startOffset == 0 && attemptCtx.Err() != nil && n < 4096 {
				_ = os.Remove(partPath)
				triedClean[mirrorIdx%len(urls)] = true
			}
			mirrorIdx = nextUntriedMirror(triedClean, mirrorIdx)
			continue
		}
		totalGot := startOffset + n
		if totalGot != size {
			// If the server gave a full 200 short body (not partial), it sent
			// an invalid/truncated response from offset 0 — discard it so the
			// next mirror starts cleanly from byte 0 rather than appending tail
			// onto corrupt bytes.
			if totalGot > size || !partial {
				_ = os.Remove(partPath)
				if !partial && startOffset == 0 {
					triedClean[mirrorIdx%len(urls)] = true
				}
			}
			lastErr = fmt.Errorf("downloaded %d bytes, want %d", totalGot, size)
			mirrorIdx = nextUntriedMirror(triedClean, mirrorIdx)
			continue
		}
		if err := verifyPart(); err != nil {
			_ = os.Remove(partPath)
			lastErr = err
			cur := mirrorIdx % len(urls)
			if startOffset == 0 {
				triedClean[cur] = true
			}
			// If we resumed from a prior mirror's partial file, retry the current
			// mirror cleanly from offset 0 before rotating so a corrupt primary
			// prefix cannot ping-pong and starve healthy backup mirrors.
			if startOffset > 0 && !triedClean[cur] && attempt+1 < maxAttempts {
				continue
			}
			next := nextUntriedMirror(triedClean, mirrorIdx)
			if attempt+1 < maxAttempts && !triedClean[next] {
				mirrorIdx = next
				continue
			}
			return err
		}
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("download failed")
	}
	return lastErr
}

func nextUntriedMirror(tried []bool, cur int) int {
	for step := 1; step <= len(tried); step++ {
		idx := (cur + step) % len(tried)
		if !tried[idx] {
			return idx
		}
	}
	return (cur + 1) % len(tried)
}

var mirrorRetryWait = func(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func verifyFileDigest(path string, wantSize int64, wantSHA256, wantSig string, ring update.Keyring) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sum := sha256.New()
	n, err := io.Copy(sum, f)
	if err != nil {
		return nil, err
	}
	if n != wantSize {
		return nil, fmt.Errorf("downloaded %d bytes, want %d", n, wantSize)
	}
	digest := sum.Sum(nil)
	if !strings.EqualFold(hex.EncodeToString(digest), wantSHA256) {
		return nil, errors.New("update checksum mismatch")
	}
	if wantSig != "" {
		if err := update.VerifyArtifactAny(ring, digest, wantSig); err != nil {
			return nil, err
		}
	}
	return digest, nil
}

func moveVerifiedFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		in.Close()
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeIn := in.Close()
	closeOut := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	if closeOut != nil {
		_ = os.Remove(dst)
		return closeOut
	}
	_ = closeIn
	_ = os.Remove(src)
	return nil
}
