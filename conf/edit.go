package conf

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

// EditJSON preserves unknown settings (including large numeric IDs) when the
// installer or panel edits a node. Publish only a complete, closed file.
func EditJSON(path string, create bool, edit func(map[string]any) error) error {
	mode := os.FileMode(0o600)
	doc := make(map[string]any)
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&doc); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		if doc == nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
			return fmt.Errorf("expected one JSON object in %s", path)
		}
	case create && os.IsNotExist(err):
		doc["Log"] = map[string]any{"Level": "warning", "Output": "", "Access": "none"}
	default:
		return err
	}
	if err := edit(doc); err != nil {
		return err
	}
	data, err := json.MarshalIndent(doc, "", "    ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".mosvpn-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// SameNodeID accepts integer IDs and their quoted form in hand-edited JSON.
func SameNodeID(value any, want int) bool {
	var id string
	switch v := value.(type) {
	case json.Number:
		id = v.String()
	case string:
		id = v
	default:
		return false
	}
	n, err := strconv.Atoi(id)
	return err == nil && n == want
}
