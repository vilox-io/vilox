package resources

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

const (
	inlineJSONFile = "content.json"
	inlineTextFile = "content.txt"
)

func inlineRevision(content []byte) string {
	digest := sha256.Sum256(content)
	return "sha256:" + hex.EncodeToString(digest[:])
}

func inlineFile(content json.RawMessage) (string, []byte, error) {
	body := bytes.TrimSpace(content)
	if len(body) == 0 {
		return "", nil, errors.New("RESOURCE_CONTENT_INVALID")
	}
	switch body[0] {
	case '{', '[':
		// Hash and materialize the same bytes after the enclosing mount is re-encoded.
		canonical, err := json.Marshal(content)
		return inlineJSONFile, canonical, err
	case '"':
		var value string
		if err := json.Unmarshal(body, &value); err != nil {
			return "", nil, errors.New("RESOURCE_CONTENT_INVALID")
		}
		return inlineTextFile, []byte(value), nil
	default:
		return "", nil, errors.New("RESOURCE_CONTENT_INVALID")
	}
}

func (manager *Manager) resourceDirectory(workspace, resourceID string) string {
	return filepath.Join(manager.Root, "workspaces", workspace, "resources", resourceID)
}

func (manager *Manager) materializeInline(workspace string, reference Reference) error {
	name, body, err := inlineFile(reference.Content)
	if err != nil {
		return err
	}
	root := manager.resourceDirectory(workspace, reference.ID)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	if err := writeContentFile(root, name, body); err != nil {
		return err
	}
	for _, stale := range []string{inlineJSONFile, inlineTextFile} {
		if stale == name {
			continue
		}
		if err := os.Remove(filepath.Join(root, stale)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (manager *Manager) removeInline(workspace, resourceID string) error {
	root := manager.resourceDirectory(workspace, resourceID)
	var result error
	for _, name := range []string{inlineJSONFile, inlineTextFile} {
		if err := os.Remove(filepath.Join(root, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
		}
	}
	return result
}

func (manager *Manager) restoreInline(workspace string, resourceIDs []string, previous map[string]Reference) error {
	var result error
	for _, id := range resourceIDs {
		if reference, ok := previous[id]; ok {
			if err := manager.materializeInline(workspace, reference); err != nil {
				result = errors.Join(result, err)
			}
			continue
		}
		if err := manager.removeInline(workspace, id); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}

func writeContentFile(root, name string, body []byte) error {
	file, err := os.CreateTemp(root, ".content-")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if _, err = file.Write(body); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	if err = os.Chmod(temp, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, filepath.Join(root, name))
}
