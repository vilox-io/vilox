package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

func validatePushFields(r request) error {
	if r.InputPort < 0 || r.InputPort > 65535 || r.InputPort != 0 && r.Operation != "push-stream" && r.Operation != "push-cleanup" {
		return fmt.Errorf("invalid upload input endpoint")
	}
	if r.Operation == "push-stream" || r.Operation == "push-cleanup" {
		id, err := hex.DecodeString(strings.TrimPrefix(r.SourceID, "source_"))
		if r.SourcePath != "" || !strings.HasPrefix(r.SourceID, "source_") || err != nil || len(id) != 16 || strings.ToLower(r.SourceID) != r.SourceID || !regexp.MustCompile(`^\d+:\d+:\d+$`).MatchString(r.ParentID) {
			return fmt.Errorf("invalid admitted stream source")
		}
	} else {
		source := request{Operation: "pull", Path: r.SourcePath, TimeoutMs: 100}
		if r.SourceID != "" || r.ParentID != "" || source.validate() != nil || r.SourcePath == r.Path {
			return fmt.Errorf("invalid App-relative push source")
		}
	}
	size, err := strconv.ParseInt(r.Bytes, 10, 64)
	if err != nil || size < 0 || strconv.FormatInt(size, 10) != r.Bytes {
		return fmt.Errorf("invalid push byte count")
	}
	sum, err := hex.DecodeString(r.SHA256)
	if err != nil || len(sum) != 32 || strings.ToLower(r.SHA256) != r.SHA256 {
		return fmt.Errorf("invalid push hash")
	}
	id, err := hex.DecodeString(r.TransferID)
	if err != nil || len(id) != 16 || strings.ToLower(r.TransferID) != r.TransferID {
		return fmt.Errorf("invalid transfer identity")
	}
	if r.Mode != "create" && r.Mode != "replace" {
		return fmt.Errorf("explicit create or replace required")
	}
	if r.Publication != "atomic" && r.Publication != "direct" {
		return fmt.Errorf("explicit atomic or direct publication required")
	}
	return nil
}

type pushPlan struct {
	protection                                                               *toolProtection
	root                                                                     *os.Root
	phase                                                                    string
	input                                                                    request
	source                                                                   *os.File
	stream                                                                   io.Reader
	parent                                                                   *os.Root
	directory                                                                *os.File
	before                                                                   os.FileInfo
	expectedTargetIdentity                                                   string
	rootIdentity, parentIdentity, sourceIdentity, target, temporary, journal string
}

// Recheck both the protected ancestry and the pinned publication directory at
// each write boundary. Same-UID adversarial namespace CAS is not promised.
func (p *pushPlan) confirmProtection() error {
	if p.protection == nil && p.input.Operation != "push-stream" && p.input.Operation != "push-cleanup" {
		return nil
	}
	if p.protection != nil {
		if err := p.protection.admit(p.root, p.input); err != nil {
			return err
		}
	}
	opened, err := p.directory.Stat()
	current, statErr := p.root.Stat(path.Dir(p.input.Path))
	if err != nil || statErr != nil || !os.SameFile(opened, current) || fileIdentity(opened) != p.parentIdentity {
		return fmt.Errorf("protected push parent changed")
	}
	if p.protection != nil {
		return p.protection.check(opened, false)
	}
	return nil
}

func (p *pushPlan) close() {
	if p.source != nil {
		p.source.Close()
	}
	if p.directory != nil {
		p.directory.Close()
	}
	if p.parent != nil {
		p.parent.Close()
	}
}

// Admission performs no pathname mutation. Later create/replace commit checks
// are atomic namespace operations, not a target-inode compare-and-swap.
func preparePush(root *os.Root, r request) (p *pushPlan, err error) {
	if err = r.validate(); err != nil {
		return nil, err
	}
	if r.Operation != "push" && r.Operation != "push-stream" {
		return nil, fmt.Errorf("push request required")
	}
	p = &pushPlan{input: r, root: root, target: path.Base(r.Path), temporary: ".vela-push-" + r.TransferID + ".part", journal: ".vela-push-" + r.TransferID + ".json"}
	admitted := p
	defer func() {
		if err != nil {
			admitted.close()
		}
	}()
	if p.target == p.temporary || p.target == p.journal {
		return nil, fmt.Errorf("reserved transfer target")
	}
	if r.Operation == "push-stream" {
		p.sourceIdentity = pushSourceIdentity(r)
	} else {
		p.source, err = root.OpenFile(r.SourcePath, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, err
		}
		p.before, err = p.source.Stat()
		if err != nil {
			return nil, err
		}
		if !p.before.Mode().IsRegular() || strconv.FormatInt(p.before.Size(), 10) != r.Bytes || fileIdentity(p.before) == "" {
			return nil, fmt.Errorf("push source type/size identity mismatch")
		}
		p.sourceIdentity = fileIdentity(p.before)
	}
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
	if err != nil {
		return nil, err
	}
	p.parentIdentity = fileIdentity(info)
	if r.Operation == "push-stream" && p.parentIdentity != r.ParentID {
		return nil, fmt.Errorf("admitted upload parent changed")
	}
	if p.parentIdentity == "" || p.rootIdentity == "" {
		return nil, fmt.Errorf("push directory identity unavailable")
	}
	for _, name := range []string{p.temporary, p.journal} {
		if _, e := p.parent.Lstat(name); !errors.Is(e, os.ErrNotExist) {
			return nil, fmt.Errorf("transfer artifact already exists or is unconfirmed")
		}
	}
	target, err := p.parent.Lstat(p.target)
	if r.Mode == "create" {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("create target is present or unconfirmed")
		}
	} else {
		if err != nil || !target.Mode().IsRegular() {
			return nil, fmt.Errorf("replace requires an admitted regular target")
		}
		p.expectedTargetIdentity = fileIdentity(target)
	}
	// Refuse unsupported directory synchronization before changing anything.
	if err = p.directory.Sync(); err != nil {
		return nil, err
	}
	return p, nil
}

type pushJournal struct {
	Protocol               int    `json:"protocol"`
	Operation              string `json:"operation"`
	TransferID             string `json:"transferId"`
	Path                   string `json:"path"`
	SourcePath             string `json:"sourcePath"`
	Mode                   string `json:"mode"`
	Publication            string `json:"publication"`
	AdmittedTargetIdentity string `json:"admittedTargetIdentity"`
	Bytes                  string `json:"bytes"`
	SHA256                 string `json:"sha256"`
	RootIdentity           string `json:"rootIdentity"`
	ParentIdentity         string `json:"parentIdentity"`
	SourceIdentity         string `json:"sourceIdentity"`
	TemporaryName          string `json:"temporaryName"`
	TemporaryIdentity      string `json:"temporaryIdentity"`
	JournalIdentity        string `json:"journalIdentity"`
	TargetIdentity         string `json:"targetIdentity"`
	State                  string `json:"state"`
}
type pushResult struct {
	Protocol        int    `json:"protocol"`
	Operation       string `json:"operation"`
	Path            string `json:"path"`
	Phase           string `json:"phase"`
	TransferID      string `json:"transferId"`
	Mode            string `json:"mode"`
	Publication     string `json:"publication"`
	Bytes           string `json:"bytes"`
	SHA256          string `json:"sha256"`
	ParentIdentity  string `json:"parentIdentity"`
	SourceIdentity  string `json:"sourceIdentity"`
	TargetIdentity  string `json:"targetIdentity"`
	JournalName     string `json:"journalName"`
	JournalIdentity string `json:"journalIdentity"`
	Atomic          bool   `json:"atomic"`
	NamespaceAtomic bool   `json:"namespaceAtomic"`
	SyncConfirmed   bool   `json:"syncConfirmed"`
	Completed       bool   `json:"completed"`
}

func samePushFile(parent *os.Root, name, id string) error {
	info, err := parent.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || fileIdentity(info) != id {
		return fmt.Errorf("transfer artifact identity changed")
	}
	return nil
}
func savePushJournal(p *pushPlan, file *os.File, value pushJournal) error {
	if err := samePushFile(p.parent, p.journal, value.JournalIdentity); err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err = file.Truncate(0); err != nil {
		return err
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if n, e := file.Write(data); e != nil {
		return e
	} else if n != len(data) {
		return io.ErrShortWrite
	}
	return file.Sync()
}

// Artifacts survive every dispatched error. Only an explicit later inspection
// and acknowledgment may resolve them; absence of a receipt never permits replay.
func push(p *pushPlan, r request, output io.Writer) error {
	if err := r.validate(); err != nil {
		return err
	}
	if (r.Operation != "push" && r.Operation != "push-stream") || p == nil || p.input != r {
		return fmt.Errorf("push request required")
	}
	if r.Operation == "push-stream" && p.stream == nil {
		return fmt.Errorf("stream source not bound")
	}
	if err := p.confirmProtection(); err != nil {
		return err
	}
	journal, err := p.parent.OpenFile(p.journal, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer journal.Close()
	if err = journal.Chmod(0600); err != nil {
		return err
	}
	info, err := journal.Stat()
	if err != nil {
		return err
	}
	value := pushJournal{Protocol: 1, Operation: r.Operation, TransferID: r.TransferID, Path: r.Path, SourcePath: r.SourcePath, Mode: r.Mode, Publication: r.Publication, AdmittedTargetIdentity: p.expectedTargetIdentity, Bytes: r.Bytes, SHA256: r.SHA256, RootIdentity: p.rootIdentity, ParentIdentity: p.parentIdentity, SourceIdentity: p.sourceIdentity, TemporaryName: p.temporary, JournalIdentity: fileIdentity(info), State: "intent"}
	if err = savePushJournal(p, journal, value); err != nil {
		return err
	}
	if err = p.directory.Sync(); err != nil {
		return err
	}
	temporary, err := p.parent.OpenFile(p.temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer temporary.Close()
	if err = temporary.Chmod(0600); err != nil {
		return err
	}
	info, err = temporary.Stat()
	if err != nil {
		return err
	}
	value.TemporaryIdentity = fileIdentity(info)
	value.State = "writing"
	if err = p.directory.Sync(); err != nil {
		return err
	}
	if err = savePushJournal(p, journal, value); err != nil {
		return err
	}
	encoder := json.NewEncoder(completeFrameWriter{output})
	if err = encoder.Encode(map[string]any{"protocol": 1, "operation": r.Operation, "phase": "writing", "transferId": r.TransferID, "temporaryName": p.temporary, "temporaryIdentity": value.TemporaryIdentity, "journalName": p.journal, "journalIdentity": value.JournalIdentity, "parentIdentity": p.parentIdentity, "sourceIdentity": p.sourceIdentity}); err != nil {
		return err
	}
	buffer, sum := make([]byte, transferChunkBytes), sha256.New()
	expected, _ := strconv.ParseInt(r.Bytes, 10, 64)
	var source io.Reader = p.source
	if r.Operation == "push-stream" {
		source = p.stream
		if source == nil {
			return fmt.Errorf("stream source not bound")
		}
	}
	var total int64
	for {
		n, readErr := source.Read(buffer)
		if n > 0 {
			if int64(n) > expected-total {
				return fmt.Errorf("push source exceeded expected bytes")
			}
			written, writeErr := temporary.Write(buffer[:n])
			if writeErr != nil {
				return writeErr
			}
			if written != n {
				return io.ErrShortWrite
			}
			sum.Write(buffer[:n])
			total += int64(n)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	if total != expected || hex.EncodeToString(sum.Sum(nil)) != r.SHA256 {
		return fmt.Errorf("push source changed or bytes/hash mismatch")
	}
	if p.source != nil {
		after, err := p.source.Stat()
		if err != nil || after.Size() != p.before.Size() || !after.ModTime().Equal(p.before.ModTime()) {
			return fmt.Errorf("push source metadata changed")
		}
	}
	if err = temporary.Sync(); err != nil {
		return err
	}
	if err = temporary.Close(); err != nil {
		return err
	}
	if err = samePushFile(p.parent, p.temporary, value.TemporaryIdentity); err != nil {
		return err
	}
	value.State = "staged"
	if err = savePushJournal(p, journal, value); err != nil {
		return err
	}
	if err = encoder.Encode(map[string]any{"protocol": 1, "operation": r.Operation, "phase": "staged", "transferId": r.TransferID, "bytes": r.Bytes, "sha256": r.SHA256}); err != nil {
		return err
	}
	value.State = "committing"
	if err = savePushJournal(p, journal, value); err != nil {
		return err
	}
	if err = samePushFile(p.parent, p.temporary, value.TemporaryIdentity); err != nil {
		return err
	}
	if err = p.confirmProtection(); err != nil {
		return err
	}
	if r.Publication == "direct" {
		err = publishDirect(p, r, journal, &value, encoder)
	} else if r.Mode == "create" {
		p.phase = "commit-create"
		err = commitNewFile(p.parent, p.directory, p.temporary, p.target)
	} else {
		p.phase = "commit-replace"
		err = p.parent.Rename(p.temporary, p.target)
	}
	if err != nil {
		return err
	}
	p.phase = "confirm-commit"
	if r.Publication == "atomic" {
		value.TargetIdentity = value.TemporaryIdentity
	}
	if err = samePushFile(p.parent, p.target, value.TargetIdentity); err != nil {
		return err
	}
	if err = p.confirmProtection(); err != nil {
		return err
	}
	// Darwin Link leaves the owned temporary name; Linux rename consumes it.
	if _, err = p.parent.Lstat(p.temporary); err == nil {
		if err = samePushFile(p.parent, p.temporary, value.TemporaryIdentity); err != nil {
			return err
		}
		if err = p.parent.Remove(p.temporary); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = p.directory.Sync(); err != nil {
		return err
	}
	if r.Operation == "push-stream" {
		if err = verifyPushDestination(p, r, value.TargetIdentity); err != nil {
			return err
		}
	}
	value.State = "committed"
	if err = savePushJournal(p, journal, value); err != nil {
		return err
	}
	return encoder.Encode(pushResult{Protocol: 1, Operation: r.Operation, Path: r.Path, Phase: "end", TransferID: r.TransferID, Mode: r.Mode, Publication: r.Publication, Bytes: r.Bytes, SHA256: r.SHA256, ParentIdentity: p.parentIdentity, SourceIdentity: p.sourceIdentity, TargetIdentity: value.TargetIdentity, JournalName: p.journal, JournalIdentity: value.JournalIdentity, Atomic: false, NamespaceAtomic: r.Publication == "atomic", SyncConfirmed: true, Completed: true})
}

// Independently reread the published inode before claiming a streamed upload.
// A receipt cannot promote a partial/changed destination to a completion.
func verifyPushDestination(p *pushPlan, r request, targetIdentity string) error {
	file, err := p.parent.OpenFile(p.target, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	before, err := file.Stat()
	expected, _ := strconv.ParseInt(r.Bytes, 10, 64)
	if err != nil || !before.Mode().IsRegular() || fileIdentity(before) != targetIdentity || before.Size() != expected {
		return fmt.Errorf("published upload identity/size changed")
	}
	sum := sha256.New()
	if _, err = io.CopyN(sum, file, expected); err != nil {
		return err
	}
	var extra [1]byte
	n, readErr := file.Read(extra[:])
	after, err := file.Stat()
	if err != nil || n != 0 || readErr != io.EOF || after.Size() != expected || !after.ModTime().Equal(before.ModTime()) || hex.EncodeToString(sum.Sum(nil)) != r.SHA256 {
		return fmt.Errorf("published upload bytes/hash changed")
	}
	if err = samePushFile(p.parent, p.target, targetIdentity); err != nil {
		return err
	}
	return p.confirmProtection()
}

// Direct publication is requested explicitly. It exposes a possibly partial
// destination during copying and on failure; it is never an atomic fallback.
func publishDirect(p *pushPlan, r request, journal *os.File, value *pushJournal, encoder *json.Encoder) error {
	p.phase = "publish-direct"
	if err := p.confirmProtection(); err != nil {
		return err
	}
	source, err := p.parent.OpenFile(p.temporary, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || fileIdentity(info) != value.TemporaryIdentity || strconv.FormatInt(info.Size(), 10) != r.Bytes {
		return fmt.Errorf("staged direct source identity changed")
	}
	flags := os.O_WRONLY | syscall.O_NONBLOCK
	if r.Mode == "create" {
		flags |= os.O_CREATE | os.O_EXCL
	}
	destination, err := p.parent.OpenFile(p.target, flags, 0600)
	if err != nil {
		return err
	}
	defer destination.Close()
	info, err = destination.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("direct target is not a regular file")
	}
	if p.protection != nil {
		if err = p.protection.check(info, true); err != nil {
			return err
		}
	}
	value.TargetIdentity = fileIdentity(info)
	if r.Mode == "replace" && value.TargetIdentity != p.expectedTargetIdentity {
		return fmt.Errorf("direct target binding changed before truncation")
	}
	if r.Mode == "create" {
		if err = destination.Chmod(0600); err != nil {
			return err
		}
	}
	value.State = "publishing"
	if err = savePushJournal(p, journal, *value); err != nil {
		return err
	}
	if err = p.directory.Sync(); err != nil {
		return err
	}
	if err = encoder.Encode(map[string]any{"protocol": 1, "operation": r.Operation, "phase": "publishing", "transferId": r.TransferID, "publication": "direct", "targetIdentity": value.TargetIdentity}); err != nil {
		return err
	}
	if err = p.confirmProtection(); err != nil {
		return err
	}
	if err = destination.Truncate(0); err != nil {
		return err
	}
	buffer, sum := make([]byte, transferChunkBytes), sha256.New()
	expected, _ := strconv.ParseInt(r.Bytes, 10, 64)
	var total int64
	for {
		n, readErr := source.Read(buffer)
		if n > 0 {
			if int64(n) > expected-total {
				return fmt.Errorf("direct staged source exceeded expected bytes")
			}
			written, writeErr := destination.Write(buffer[:n])
			if writeErr != nil {
				return writeErr
			}
			if written != n {
				return io.ErrShortWrite
			}
			sum.Write(buffer[:n])
			total += int64(n)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	if total != expected || hex.EncodeToString(sum.Sum(nil)) != r.SHA256 {
		return fmt.Errorf("direct staged source bytes/hash changed")
	}
	info, err = destination.Stat()
	if err != nil {
		return err
	}
	if fileIdentity(info) != value.TargetIdentity || info.Size() != expected {
		return fmt.Errorf("direct target changed during copy")
	}
	if err = destination.Sync(); err != nil {
		return err
	}
	return destination.Close()
}

func pushSourceIdentity(r request) string {
	if r.InputPort != 0 {
		return "tcp:" + r.SourceID
	}
	return "stdin:" + r.SourceID
}
