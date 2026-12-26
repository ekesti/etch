package updater

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

type persistedState struct {
	Entries map[string]persistedEntry `json:"entries,omitempty"`
}

type persistedEntry struct {
	ETag        string `json:"etag,omitempty"`
	RawManifest []byte `json:"rawManifest,omitempty"`
	MaxSequence uint64 `json:"maxSequence,omitzero"`
}

func (c *Client) statePath() string {
	return filepath.Join(c.cacheDir(), "state.json")
}

// JSON errors can quote state keys, which contain the full feed URL.
func stateErrorAttr(err error) slog.Attr {
	switch e := err.(type) {
	case *json.SemanticError:
		return slog.Int64("byte_offset", e.ByteOffset)
	case *jsontext.SyntacticError:
		return slog.Int64("byte_offset", e.ByteOffset)
	default:
		return slog.Attr{}
	}
}

func (c *Client) loadStateLocked() {
	if c.stateLoaded {
		return
	}
	c.stateLoaded = true
	data, err := readAppFile(c.statePath())
	if err != nil || len(data) == 0 {
		return
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		log.Warn("ignoring corrupt state file", "path", c.statePath(), stateErrorAttr(err))
		return
	}
	c.state = st
}

func (c *Client) getStateEntry(key string) (persistedEntry, bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.loadStateLocked()
	e, ok := c.state.Entries[key]
	if ok && len(e.RawManifest) > 0 {
		e.RawManifest = bytes.Clone(e.RawManifest)
	}
	return e, ok
}

func (c *Client) checkAndRecordState(key string, seq uint64, etag string, raw []byte, notModified bool) error {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.loadStateLocked()

	entry := c.state.Entries[key]
	if entry.MaxSequence > 0 && seq < entry.MaxSequence {
		return fmt.Errorf("%w: manifest sequence %d is older than seen sequence %d", ErrRollback, seq, entry.MaxSequence)
	}

	changed := false
	if seq > entry.MaxSequence {
		entry.MaxSequence = seq
		changed = true
	}
	if !notModified {
		if etag != "" {
			if entry.ETag != etag || !bytes.Equal(entry.RawManifest, raw) {
				entry.ETag = etag
				entry.RawManifest = bytes.Clone(raw)
				changed = true
			}
		} else if entry.ETag != "" || len(entry.RawManifest) > 0 {
			entry.ETag = ""
			entry.RawManifest = nil
			changed = true
		}
	} else if etag != "" && etag != entry.ETag {
		entry.ETag = etag
		changed = true
	}

	if !changed {
		return nil
	}
	if c.state.Entries == nil {
		c.state.Entries = make(map[string]persistedEntry)
	}
	c.state.Entries[key] = entry
	if err := c.saveStateLocked(); err != nil {
		return fmt.Errorf("updater: persisting update state: %w", err)
	}
	return nil
}

func (c *Client) saveStateLocked() error {
	p := c.statePath()
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(&c.state)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(p)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_, werr := tmp.Write(data)
	serr := tmp.Sync()
	cerr := tmp.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = os.Remove(tmpName)
		if werr != nil {
			return werr
		}
		if serr != nil {
			return serr
		}
		return cerr
	}
	if err := replaceFile(tmpName, p); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
