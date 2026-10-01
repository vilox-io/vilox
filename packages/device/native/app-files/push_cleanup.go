package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"syscall"
	"unicode/utf8"
)

type pushCleanupPlan struct {
	plan    *pushPlan
	journal *pushJournal
}

func decodePushJournal(data []byte) (pushJournal, error) {
	if !utf8.Valid(data) {
		return pushJournal{}, fmt.Errorf("invalid upload journal encoding")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return pushJournal{}, fmt.Errorf("invalid upload journal")
	}
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return pushJournal{}, fmt.Errorf("ambiguous upload journal")
		}
		switch key {
		case "protocol", "operation", "transferId", "path", "sourcePath", "mode", "publication", "admittedTargetIdentity", "bytes", "sha256", "rootIdentity", "parentIdentity", "sourceIdentity", "temporaryName", "temporaryIdentity", "journalIdentity", "targetIdentity", "state":
		default:
			return pushJournal{}, fmt.Errorf("unknown upload journal field")
		}
		seen[key] = true
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return pushJournal{}, fmt.Errorf("invalid upload journal field")
		}
		if key != "protocol" && !canonicalJSONString(value) {
			return pushJournal{}, fmt.Errorf("invalid upload journal string")
		}
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') || decoder.Decode(new(any)) != io.EOF {
		return pushJournal{}, fmt.Errorf("incomplete upload journal")
	}
	var journal pushJournal
	if json.Unmarshal(data, &journal) != nil {
		return journal, fmt.Errorf("invalid upload journal")
	}
	return journal, nil
}

// Called only after the controller has proved the original resource revoked
// or the completed transfer drained. It never removes the destination.
func preparePushCleanup(root *os.Root, r request) (*pushCleanupPlan, error) {
	stream := r
	stream.Operation = "push-stream"
	if r.Operation != "push-cleanup" || stream.validate() != nil {
		return nil, fmt.Errorf("invalid upload cleanup")
	}
	p := &pushPlan{root: root, input: r, target: path.Base(r.Path), temporary: ".vela-push-" + r.TransferID + ".part", journal: ".vela-push-" + r.TransferID + ".json"}
	failed := true
	defer func() {
		if failed {
			p.close()
		}
	}()
	info, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	p.rootIdentity = fileIdentity(info)
	p.parent, err = root.OpenRoot(path.Dir(r.Path))
	if err != nil {
		return nil, err
	}
	p.directory, err = p.parent.OpenFile(".", os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err = p.directory.Stat()
	if err != nil || fileIdentity(info) != r.ParentID {
		return nil, fmt.Errorf("upload cleanup parent changed")
	}
	p.parentIdentity = r.ParentID
	file, err := p.parent.OpenFile(p.journal, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		if _, err = p.parent.Lstat(p.temporary); !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("unbound upload temporary remains")
		}
		failed = false
		return &pushCleanupPlan{plan: p}, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16384 {
		return nil, fmt.Errorf("invalid upload journal file")
	}
	data, err := io.ReadAll(io.LimitReader(file, 16385))
	if err != nil || len(data) > 16384 {
		return nil, fmt.Errorf("upload journal bound")
	}
	j, err := decodePushJournal(data)
	if err != nil || j.Protocol != 1 || j.Operation != "push-stream" || j.TransferID != r.TransferID || j.Path != r.Path || j.SourcePath != "" || j.SourceIdentity != pushSourceIdentity(r) || j.Mode != r.Mode || j.Publication != r.Publication || j.Bytes != r.Bytes || j.SHA256 != r.SHA256 || j.RootIdentity != p.rootIdentity || j.ParentIdentity != r.ParentID || j.JournalIdentity != fileIdentity(info) || j.TemporaryName != p.temporary {
		return nil, fmt.Errorf("upload journal binding changed")
	}
	if err = samePushFile(p.parent, p.journal, j.JournalIdentity); err != nil {
		return nil, err
	}
	if _, err = p.parent.Lstat(p.temporary); err == nil {
		if err = samePushFile(p.parent, p.temporary, j.TemporaryIdentity); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	failed = false
	return &pushCleanupPlan{plan: p, journal: &j}, nil
}

func cleanupPush(c *pushCleanupPlan) error {
	p := c.plan
	if err := p.confirmProtection(); err != nil {
		return err
	}
	if c.journal != nil {
		if _, err := p.parent.Lstat(p.temporary); err == nil {
			if err = samePushFile(p.parent, p.temporary, c.journal.TemporaryIdentity); err != nil {
				return err
			}
			if err = p.parent.Remove(p.temporary); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := p.confirmProtection(); err != nil {
			return err
		}
		if err := samePushFile(p.parent, p.journal, c.journal.JournalIdentity); err != nil {
			return err
		}
		if err := p.parent.Remove(p.journal); err != nil {
			return err
		}
	}
	return p.directory.Sync()
}
