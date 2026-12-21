// Package cfgfile is the one writer of ~/.gleann/config.json. It reads the file as a JSON object, changes only the
// keys it is told to, and writes it back atomically with mode 0600. Every other key keeps its value (byte for byte
// up to indentation) and its position, whether or not this version of gleann knows it, so a save from the TUI,
// `gleann config set`, the settings API or POST /api/config cannot lose a setting it did not touch.
package cfgfile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann/internal/fsretry"
	"github.com/tevfik/gleann/internal/store"
)

var mu sync.Mutex // one read-modify-write at a time within a process

type entry struct {
	key string
	val json.RawMessage
}

// Edit applies set (key -> value, marshalled as JSON) and remove (keys) to the object in path, creating the file when
// it is missing. A key whose new value equals the stored one is left untouched; a new key is appended in sorted
// order. A file that is not a JSON object is refused and left as it is.
func Edit(path string, set map[string]any, remove []string) error {
	return Update(path, func(map[string]json.RawMessage) (map[string]any, []string, error) { return set, remove, nil })
}

// Update is Edit for a change that depends on what is stored: fn receives the current keys of the file (empty for a
// missing file) while the writer holds its lock, and returns what to set and remove. An error from fn leaves the
// file untouched. Reading the file anywhere else to decide a write races with the other writers.
func Update(path string, fn func(cur map[string]json.RawMessage) (set map[string]any, remove []string, err error)) error {
	mu.Lock()
	defer mu.Unlock()
	// A config.json that is a symlink stays one: the target is edited.
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	lk, err := store.AcquireLockWait(path+".lock", 10*time.Second)
	if err != nil {
		return fmt.Errorf("locking %s: %w", path, err)
	}
	defer lk.Release()
	var entries []entry
	if raw, err := fsretry.ReadFile(path); err == nil {
		if len(strings.TrimSpace(string(raw))) > 0 {
			if entries, err = parseObject(raw); err != nil {
				return fmt.Errorf("existing %s is not valid JSON (%v); fix or remove it — not overwritten", path, err)
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	index := map[string]int{}
	cur := make(map[string]json.RawMessage, len(entries))
	for i, e := range entries {
		index[e.key] = i
		cur[e.key] = e.val
	}
	set, remove, err := fn(cur)
	if err != nil {
		return err
	}
	drop := map[string]bool{}
	for _, k := range remove {
		if _, ok := set[k]; !ok {
			drop[k] = true
		}
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		nv, err := json.Marshal(set[k])
		if err != nil {
			return fmt.Errorf("encoding %s: %w", k, err)
		}
		if i, ok := index[k]; ok {
			if sameJSON(entries[i].val, nv) {
				continue
			}
			entries[i].val = nv
			continue
		}
		index[k] = len(entries)
		entries = append(entries, entry{k, nv})
	}
	var out []entry
	for _, e := range entries {
		if !drop[e.key] {
			out = append(out, e)
		}
	}
	if len(entries) == 0 && len(set) == 0 && len(remove) > 0 { // removing keys from nothing creates no file
		return nil
	}
	data, err := render(out)
	if err != nil {
		return err
	}
	return writeSecret(path, data)
}

func sameJSON(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

func parseObject(raw []byte) ([]entry, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, fmt.Errorf("not a JSON object")
	}
	var entries []entry
	seen := map[string]int{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := kt.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		if i, ok := seen[key]; ok { // a repeated key: the last value wins, as in encoding/json
			entries[i].val = v
			continue
		}
		seen[key] = len(entries)
		entries = append(entries, entry{key, v})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected data after the JSON object")
	}
	return entries, nil
}

func render(entries []entry) ([]byte, error) {
	if len(entries) == 0 {
		return []byte("{}\n"), nil
	}
	var b bytes.Buffer
	b.WriteString("{\n")
	for i, e := range entries {
		k, _ := json.Marshal(e.key)
		b.WriteString("  ")
		b.Write(k)
		b.WriteString(": ")
		if err := json.Indent(&b, e.val, "  ", "  "); err != nil {
			return nil, err
		}
		if i < len(entries)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("}")
	return b.Bytes(), nil
}

// writeSecret writes data to path atomically with mode 0600 (the config holds API keys; an existing looser file is
// tightened).
func writeSecret(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	// Flush to disk before the rename: a crash must not leave an empty config.
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return fsretry.Rename(tmp.Name(), path)
}
