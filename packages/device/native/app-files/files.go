package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"
)

type request struct {
	Operation   string `json:"operation"`
	Path        string `json:"path"`
	MaxBytes    int    `json:"maxBytes,omitempty"`
	MaxEntries  int    `json:"maxEntries,omitempty"`
	TimeoutMs   int    `json:"timeoutMs"`
	Parents     *bool  `json:"parents,omitempty"`
	Recursive   *bool  `json:"recursive,omitempty"`
	SourcePath  string `json:"sourcePath,omitempty"`
	SourceID    string `json:"sourceId,omitempty"`
	ParentID    string `json:"parentIdentity,omitempty"`
	Bytes       string `json:"bytes,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Publication string `json:"publication,omitempty"`
	TransferID  string `json:"transferId,omitempty"`
	InputPort   int    `json:"inputPort,omitempty"`
}
type entry struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modifiedAt"`
}
type result struct {
	Protocol          int      `json:"protocol"`
	Operation         string   `json:"operation"`
	Path              string   `json:"path"`
	Atomic            bool     `json:"atomic"`
	Truncated         bool     `json:"truncated"`
	Entries           *[]entry `json:"entries,omitempty"`
	ListingComplete   *bool    `json:"listingComplete,omitempty"`
	Data              *string  `json:"data,omitempty"`
	Bytes             *int     `json:"bytes,omitempty"`
	SHA256            string   `json:"sha256,omitempty"`
	ObservedSize      *int64   `json:"observedSize,omitempty"`
	ChangedDuringRead *bool    `json:"changedDuringRead,omitempty"`
}

// Mutation requests must not accept duplicate or case-folded field names.
// Decode the same flat, canonical key set emitted by the public schema.
func decodeRequest(data []byte) (request, error) {
	if !utf8.Valid(data) {
		return request{}, fmt.Errorf("invalid request encoding")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return request{}, fmt.Errorf("expected request object")
	}
	seen := make(map[string]bool)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return request{}, err
		}
		key, ok := token.(string)
		if !ok || seen[key] {
			return request{}, fmt.Errorf("duplicate request field")
		}
		switch key {
		case "operation", "path", "maxBytes", "maxEntries", "timeoutMs", "parents", "recursive", "sourcePath", "sourceId", "parentIdentity", "bytes", "sha256", "mode", "publication", "transferId", "inputPort":
		default:
			return request{}, fmt.Errorf("unknown request field")
		}
		seen[key] = true
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return request{}, err
		}
		if (key == "path" || key == "sourcePath") && !canonicalJSONString(value) {
			return request{}, fmt.Errorf("invalid path encoding")
		}
	}
	end, err := decoder.Token()
	if err != nil || end != json.Delim('}') || decoder.Decode(new(any)) != io.EOF {
		return request{}, fmt.Errorf("trailing request data")
	}
	var input request
	if err := json.Unmarshal(data, &input); err != nil {
		return request{}, err
	}
	for key := range seen {
		if key == "operation" || key == "path" || key == "timeoutMs" {
			continue
		}
		if !(input.Operation == "list" && (key == "maxBytes" || key == "maxEntries") || input.Operation == "read" && key == "maxBytes" || input.Operation == "mkdir" && key == "parents" || input.Operation == "remove" && key == "recursive" || input.Operation == "push" && key == "sourcePath" || (input.Operation == "push-stream" || input.Operation == "push-cleanup") && (key == "sourceId" || key == "parentIdentity" || key == "inputPort") || (input.Operation == "push" || input.Operation == "push-stream" || input.Operation == "push-cleanup") && (key == "bytes" || key == "sha256" || key == "mode" || key == "publication" || key == "transferId")) {
			return request{}, fmt.Errorf("field does not belong to operation")
		}
	}
	return input, nil
}

// encoding/json repairs unpaired UTF-16 escapes with U+FFFD. A filesystem
// mutation cannot silently change the requested path during decoding.
func canonicalJSONString(raw []byte) bool {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return false
	}
	for i := 1; i < len(raw)-1; i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		if i+4 >= len(raw)-1 {
			return false
		}
		unit, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if unit >= 0xdc00 && unit <= 0xdfff {
			return false
		}
		if unit >= 0xd800 && unit <= 0xdbff {
			if i+6 >= len(raw)-1 || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return false
			}
			low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
			if err != nil || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return true
}

func (r request) validate() error {
	maximumTimeout := 10000
	if r.Operation == "pull" || r.Operation == "push" || r.Operation == "push-stream" {
		maximumTimeout = 600000
	}
	if r.TimeoutMs < 100 || r.TimeoutMs > maximumTimeout {
		return fmt.Errorf("invalid operation budget")
	}
	if !utf8.ValidString(r.Path) || len(r.Path) > 4096 || r.Path == "" || strings.ContainsAny(r.Path, "\\\x00\r\n") || strings.HasPrefix(r.Path, "/") {
		return fmt.Errorf("invalid relative App path")
	}
	if r.Path != "." {
		for _, part := range strings.Split(r.Path, "/") {
			if part == "" || part == "." || part == ".." {
				return fmt.Errorf("invalid relative App path")
			}
		}
	}
	if r.Operation != "push" && r.Operation != "push-stream" && r.Operation != "push-cleanup" && (r.SourcePath != "" || r.SourceID != "" || r.ParentID != "" || r.Bytes != "" || r.SHA256 != "" || r.Mode != "" || r.Publication != "" || r.TransferID != "") {
		return fmt.Errorf("push fields on another operation")
	}
	switch r.Operation {
	case "list":
		if r.MaxEntries < 1 || r.MaxEntries > 1000 || r.MaxBytes < 1024 || r.MaxBytes > 1048576 || r.Parents != nil || r.Recursive != nil {
			return fmt.Errorf("invalid list bounds")
		}
	case "read":
		if r.MaxBytes < 1 || r.MaxBytes > 1048576 || r.MaxEntries != 0 || r.Path == "." || r.Parents != nil || r.Recursive != nil {
			return fmt.Errorf("invalid file read bounds")
		}
	case "pull":
		if r.Path == "." || r.MaxBytes != 0 || r.MaxEntries != 0 || r.Parents != nil || r.Recursive != nil {
			return fmt.Errorf("invalid file transfer request")
		}
	case "push", "push-stream", "push-cleanup":
		if r.Path == "." || r.MaxBytes != 0 || r.MaxEntries != 0 || r.Parents != nil || r.Recursive != nil {
			return fmt.Errorf("invalid push request")
		}
		if err := validatePushFields(r); err != nil {
			return err
		}
	case "mkdir":
		if r.Path == "." || r.MaxBytes != 0 || r.MaxEntries != 0 || r.Parents == nil || r.Recursive != nil {
			return fmt.Errorf("invalid directory mutation")
		}
	case "remove":
		if r.Path == "." || r.MaxBytes != 0 || r.MaxEntries != 0 || r.Recursive == nil || r.Parents != nil {
			return fmt.Errorf("invalid removal mutation")
		}
	default:
		return fmt.Errorf("unsupported file operation")
	}
	return nil
}
func kind(mode os.FileMode) string {
	switch {
	case mode.IsRegular():
		return "file"
	case mode.IsDir():
		return "directory"
	case mode&os.ModeSymlink != 0:
		return "symlink"
	default:
		return "other"
	}
}

// OpenRoot is the containment boundary. All metadata and content accesses
// remain descriptor-rooted. Lexical checks only reject unsupported syntax.
func query(root *os.Root, r request) (result, error) {
	if err := r.validate(); err != nil {
		return result{}, err
	}
	if r.Operation != "list" && r.Operation != "read" {
		return result{}, fmt.Errorf("mutation cannot enter the readonly query path")
	}
	out := result{Protocol: 1, Operation: r.Operation, Path: r.Path, Atomic: false}
	if r.Operation == "list" {
		directory, err := root.OpenRoot(r.Path)
		if err != nil {
			return result{}, err
		}
		defer directory.Close()
		file, err := directory.OpenFile(".", os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return result{}, err
		}
		defer file.Close()
		children, err := file.ReadDir(r.MaxEntries + 1)
		if err != nil && err != io.EOF {
			return result{}, err
		}
		complete := len(children) <= r.MaxEntries
		out.ListingComplete = &complete
		out.Truncated = !complete
		if !complete {
			children = children[:r.MaxEntries]
		}
		entries := make([]entry, 0, len(children))
		out.Entries = &entries
		envelope, err := json.Marshal(out)
		if err != nil {
			return result{}, err
		}
		encodedBytes := len(envelope) + 1 // Reserve one byte for a changed completeness flag.
		if encodedBytes > r.MaxBytes {
			return result{}, fmt.Errorf("directory envelope exceeds byte budget")
		}
		for _, child := range children {
			name := child.Name()
			if !utf8.ValidString(name) || name == "." || name == ".." || strings.Contains(name, "/") {
				return result{}, fmt.Errorf("unsupported filename encoding")
			}
			// DirEntry.Info may depend on a pathname. Use the admitted directory Root.
			info, err := directory.Lstat(name)
			if err != nil {
				return result{}, err
			}
			candidate := entry{Name: name, Path: path.Join(r.Path, name), Kind: kind(info.Mode()), Size: info.Size(), ModifiedAt: info.ModTime().UTC().Format("2006-01-02T15:04:05.000000000Z")}
			encoded, err := json.Marshal(candidate)
			if err != nil {
				return result{}, err
			}
			additional := len(encoded)
			if len(entries) > 0 {
				additional++
			}
			if encodedBytes+additional > r.MaxBytes {
				complete = false
				out.Truncated = true
				break
			}
			encodedBytes += additional
			entries = append(entries, candidate)
		}
		out.Entries = &entries
		return out, nil
	}
	// Nonblocking open prevents a raced-in FIFO from blocking before type checks.
	file, err := root.OpenFile(r.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return result{}, err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return result{}, err
	}
	if !before.Mode().IsRegular() {
		return result{}, fmt.Errorf("App data read requires a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(r.MaxBytes)+1))
	if err != nil {
		return result{}, err
	}
	after, err := file.Stat()
	if err != nil {
		return result{}, err
	}
	if len(data) > r.MaxBytes {
		out.Truncated = true
		data = data[:r.MaxBytes]
	}
	encoded := base64.StdEncoding.EncodeToString(data)
	count := len(data)
	sum := sha256.Sum256(data)
	size := before.Size()
	changed := before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime())
	out.Data = &encoded
	out.Bytes = &count
	out.SHA256 = hex.EncodeToString(sum[:])
	out.ObservedSize = &size
	out.ChangedDuringRead = &changed
	return out, nil
}
