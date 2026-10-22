package orchestrator

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxContextArchiveEntries = 256
	maxContextDocumentDepth  = 64
	maxContextDocumentNodes  = 65536
)

var (
	errContextDocumentInvalid = errors.New("CONTEXT_DOCUMENT_INVALID")
	errContextDocumentBudget  = errors.New("CONTEXT_DOCUMENT_BUDGET_EXCEEDED")
	errContextDocumentEmpty   = errors.New("CONTEXT_DOCUMENT_EMPTY")
)

func contextAttachmentPath(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".csv", ".xlsx", ".docx", ".xmind":
		return true
	}
	return false
}

func contextAttachmentText(ctx context.Context, name string, raw []byte) (string, error) {
	if strings.EqualFold(filepath.Ext(name), ".csv") {
		return contextCSVText(ctx, raw)
	}
	files, err := contextArchive(ctx, raw)
	if err != nil {
		return "", err
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".xlsx":
		return contextXLSXText(ctx, files)
	case ".docx":
		return contextDOCXText(ctx, files)
	case ".xmind":
		return contextXMindText(ctx, files)
	}
	return "", errContextDocumentInvalid
}

// Read each ZIP entry through a bounded stream, including unused resources, so
// CRC errors and excess decompression cannot hide in an unselected entry.
func contextArchive(ctx context.Context, raw []byte) (map[string][]byte, error) {
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, errContextDocumentInvalid
	}
	if len(archive.File) > maxContextArchiveEntries {
		return nil, errContextDocumentBudget
	}
	files := map[string][]byte{}
	seen := map[string]bool{}
	total := 0
	for _, entry := range archive.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(entry.Name, "/")
		if name == "" || name == "." || path.Clean(name) != name || strings.ContainsAny(name, "\\:\x00") || strings.HasPrefix(name, "/") || name == ".." || strings.HasPrefix(name, "../") || seen[name] || entry.Flags&0x41 != 0 {
			return nil, errContextDocumentInvalid
		}
		seen[name] = true
		if entry.UncompressedSize64 > maxContextBytes || entry.UncompressedSize64 > uint64(maxContextBytes-total) {
			return nil, errContextDocumentBudget
		}
		reader, err := entry.Open()
		if err != nil {
			return nil, errContextDocumentInvalid
		}
		body, readErr := io.ReadAll(io.LimitReader(reader, int64(maxContextBytes-total)+1))
		closeErr := reader.Close()
		if len(body) > maxContextBytes-total {
			return nil, errContextDocumentBudget
		}
		if readErr != nil || closeErr != nil || uint64(len(body)) != entry.UncompressedSize64 {
			return nil, errContextDocumentInvalid
		}
		total += len(body)
		if !entry.FileInfo().IsDir() {
			if !entry.Mode().IsRegular() {
				return nil, errContextDocumentInvalid
			}
			files[name] = body
		}
	}
	return files, nil
}

type contextDocumentText struct{ strings.Builder }

func (out *contextDocumentText) add(value string) error {
	if len(value) > maxContextFileBytes-out.Len() {
		return errContextDocumentBudget
	}
	out.WriteString(value)
	return nil
}
func (out *contextDocumentText) result() (string, error) {
	if out.Len() == 0 {
		return "", errContextDocumentEmpty
	}
	return out.String(), nil
}
func contextQuoted(value string) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}
func contextColumn(index int) string {
	var column string
	for index++; index > 0; index = (index - 1) / 26 {
		column = string(rune('A'+(index-1)%26)) + column
	}
	return column
}

// Unlike encoding/csv.Reader's blank-line skipping, requirements retain every
// logical row and empty cell, including quoted commas and embedded newlines.
func contextCSVText(ctx context.Context, raw []byte) (string, error) {
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 || bytes.HasPrefix(raw, []byte("PK\x03\x04")) {
		return "", errContextDocumentInvalid
	}
	text := strings.TrimPrefix(string(raw), "\uFEFF")
	var out contextDocumentText
	var cell strings.Builder
	column, row := 0, 1
	quoted, closed, pending := false, false, false
	flushCell := func() error {
		if column == 0 {
			if err := out.add("CSV row " + strconv.Itoa(row) + "\n"); err != nil {
				return err
			}
		}
		err := out.add(contextColumn(column) + strconv.Itoa(row) + ": " + contextQuoted(cell.String()) + "\n")
		cell.Reset()
		column++
		closed = false
		return err
	}
	for i := 0; i < len(text); i++ {
		if i%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		c := text[i]
		pending = true
		if quoted {
			if c == '"' {
				if i+1 < len(text) && text[i+1] == '"' {
					cell.WriteByte('"')
					i++
				} else {
					quoted, closed = false, true
				}
			} else {
				cell.WriteByte(c)
			}
			continue
		}
		switch c {
		case '"':
			if cell.Len() != 0 || closed {
				return "", errContextDocumentInvalid
			}
			quoted = true
		case ',':
			if err := flushCell(); err != nil {
				return "", err
			}
		case '\r', '\n':
			if c == '\r' && i+1 < len(text) && text[i+1] == '\n' {
				i++
			}
			if err := flushCell(); err != nil {
				return "", err
			}
			column, pending = 0, false
			row++
		default:
			if closed {
				return "", errContextDocumentInvalid
			}
			cell.WriteByte(c)
		}
	}
	if quoted {
		return "", errContextDocumentInvalid
	}
	if pending {
		if err := flushCell(); err != nil {
			return "", err
		}
	}
	return out.result()
}

// Parts retain XML's actual mixed-content order. Only the standard XML entity
// set is decoded; DTDs, custom entities and external resources are rejected.
type contextXMLNode struct {
	name     string
	attrs    map[string]string
	parts    []any
	children []*contextXMLNode
}

func contextXML(ctx context.Context, raw []byte, rootName string) (*contextXMLNode, error) {
	if len(raw) == 0 || !utf8.Valid(raw) {
		return nil, errContextDocumentInvalid
	}
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	var root *contextXMLNode
	var stack []*contextXMLNode
	nodes := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errContextDocumentInvalid
		}
		switch token := token.(type) {
		case xml.Directive:
			return nil, errContextDocumentInvalid
		case xml.StartElement:
			nodes++
			if len(stack) >= maxContextDocumentDepth || nodes > maxContextDocumentNodes {
				return nil, errContextDocumentBudget
			}
			node := &contextXMLNode{name: token.Name.Local, attrs: map[string]string{}}
			for _, attr := range token.Attr {
				if _, exists := node.attrs[attr.Name.Local]; exists {
					return nil, errContextDocumentInvalid
				}
				node.attrs[attr.Name.Local] = attr.Value
			}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.parts = append(parent.parts, node)
				parent.children = append(parent.children, node)
			} else if root != nil {
				return nil, errContextDocumentInvalid
			} else {
				root = node
			}
			stack = append(stack, node)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				node := stack[len(stack)-1]
				node.parts = append(node.parts, string(token))
			} else if len(bytes.TrimSpace(token)) > 0 {
				return nil, errContextDocumentInvalid
			}
		}
	}
	if root == nil || root.name != rootName || len(stack) != 0 {
		return nil, errContextDocumentInvalid
	}
	return root, nil
}
func (node *contextXMLNode) all(name string) []*contextXMLNode {
	var found []*contextXMLNode
	if node != nil {
		for _, child := range node.children {
			if child.name == name {
				found = append(found, child)
			}
		}
	}
	return found
}
func (node *contextXMLNode) one(name string) *contextXMLNode {
	children := node.all(name)
	if len(children) == 1 {
		return children[0]
	}
	return nil
}
func (node *contextXMLNode) text() string {
	if node == nil {
		return ""
	}
	var text strings.Builder
	for _, part := range node.parts {
		switch part := part.(type) {
		case string:
			text.WriteString(part)
		case *contextXMLNode:
			text.WriteString(part.text())
		}
	}
	return text.String()
}

func contextXLSXText(ctx context.Context, files map[string][]byte) (string, error) {
	workbook, err := contextXML(ctx, files["xl/workbook.xml"], "workbook")
	if err != nil {
		return "", err
	}
	rels, err := contextXML(ctx, files["xl/_rels/workbook.xml.rels"], "Relationships")
	if err != nil {
		return "", err
	}
	var shared []string
	if raw, exists := files["xl/sharedStrings.xml"]; exists {
		stringsXML, err := contextXML(ctx, raw, "sst")
		if err != nil {
			return "", err
		}
		for _, item := range stringsXML.all("si") {
			shared = append(shared, contextRichString(item))
		}
	}
	targets := map[string]string{}
	relationships := map[string]bool{}
	for _, rel := range rels.all("Relationship") {
		id := rel.attrs["Id"]
		if id == "" || relationships[id] {
			return "", errContextDocumentInvalid
		}
		relationships[id] = true
		if rel.attrs["TargetMode"] == "External" {
			continue
		}
		target, err := contextPackageTarget("xl/workbook.xml", rel.attrs["Target"])
		if err != nil {
			return "", err
		}
		targets[id] = target
	}
	var out contextDocumentText
	cells := 0
	for _, sheet := range workbook.one("sheets").all("sheet") {
		target := targets[sheet.attrs["id"]]
		if target == "" || sheet.attrs["name"] == "" {
			return "", errContextDocumentInvalid
		}
		worksheet, err := contextXML(ctx, files[target], "worksheet")
		if err != nil {
			return "", err
		}
		if err = out.add("Sheet " + contextQuoted(sheet.attrs["name"]) + "\n"); err != nil {
			return "", err
		}
		for _, row := range worksheet.one("sheetData").all("row") {
			number, err := strconv.Atoi(row.attrs["r"])
			if err != nil || number < 1 || number > 1048576 {
				return "", errContextDocumentInvalid
			}
			for _, cell := range row.all("c") {
				ref := cell.attrs["r"]
				if !contextCellReference(ref, number) || len(cell.all("v")) > 1 || len(cell.all("f")) > 1 || len(cell.all("is")) > 1 {
					return "", errContextDocumentInvalid
				}
				value := cell.one("v").text()
				switch cell.attrs["t"] {
				case "s":
					if value != "" {
						if strings.IndexFunc(value, func(char rune) bool { return char < '0' || char > '9' }) >= 0 {
							return "", errContextDocumentInvalid
						}
						index, err := strconv.Atoi(value)
						if err != nil || index < 0 || index >= len(shared) {
							return "", errContextDocumentInvalid
						}
						value = shared[index]
					}
				case "inlineStr":
					value = contextRichString(cell.one("is"))
				}
				line := ref + ": " + contextQuoted(value)
				if formula := cell.one("f"); formula != nil {
					if cell.one("v") == nil {
						line += " [formula; no cached value; not executed]"
					} else {
						line += " [formula cached value; not executed]"
					}
				}
				if err = out.add(line + "\n"); err != nil {
					return "", err
				}
				cells++
			}
		}
	}
	if cells == 0 {
		return "", errContextDocumentEmpty
	}
	return out.result()
}

func contextRichString(node *contextXMLNode) string {
	var out strings.Builder
	if node != nil {
		for _, child := range node.children {
			if child.name == "t" {
				out.WriteString(child.text())
			} else if child.name == "r" {
				out.WriteString(child.one("t").text())
			}
		}
	}
	return out.String()
}
func contextPackageTarget(owner, target string) (string, error) {
	uri, err := url.Parse(target)
	if err != nil || uri.IsAbs() || uri.Host != "" || uri.RawQuery != "" || uri.Fragment != "" || uri.Path == "" || strings.ContainsAny(uri.Path, "\\\x00") {
		return "", errContextDocumentInvalid
	}
	resolved := path.Clean(path.Join(path.Dir(owner), uri.Path))
	if strings.HasPrefix(uri.Path, "/") {
		resolved = path.Clean(strings.TrimPrefix(uri.Path, "/"))
	}
	if resolved == "." || resolved == ".." || strings.HasPrefix(resolved, "../") {
		return "", errContextDocumentInvalid
	}
	return resolved, nil
}
func contextCellReference(ref string, row int) bool {
	index := 0
	for index < len(ref) && ref[index] >= 'A' && ref[index] <= 'Z' {
		index++
	}
	if index == 0 || index > 3 || index == len(ref) {
		return false
	}
	column := 0
	for _, letter := range ref[:index] {
		column = column*26 + int(letter-'A'+1)
	}
	return column <= 16384 && ref[index:] == strconv.Itoa(row)
}

func contextDOCXText(ctx context.Context, files map[string][]byte) (string, error) {
	document, err := contextXML(ctx, files["word/document.xml"], "document")
	if err != nil {
		return "", err
	}
	body := document.one("body")
	if body == nil {
		return "", errContextDocumentInvalid
	}
	var out contextDocumentText
	var visit func(*contextXMLNode, string) error
	visit = func(node *contextXMLNode, prefix string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if node.name == "p" {
			text := contextWordText(node)
			if strings.TrimSpace(text) != "" {
				return out.add(prefix + contextQuoted(text) + "\n")
			}
			return nil
		}
		if node.name == "tbl" {
			for row, item := range node.all("tr") {
				for column, cell := range item.all("tc") {
					if err := visit(cell, prefix+"Table row "+strconv.Itoa(row+1)+" cell "+strconv.Itoa(column+1)+": "); err != nil {
						return err
					}
				}
			}
			return nil
		}
		for _, child := range node.children {
			if err := visit(child, prefix); err != nil {
				return err
			}
		}
		return nil
	}
	if err = visit(body, ""); err != nil {
		return "", err
	}
	return out.result()
}
func contextWordText(node *contextXMLNode) string {
	switch node.name {
	case "t":
		return node.text()
	case "tab":
		return "\t"
	case "br", "cr":
		return "\n"
	}
	var out strings.Builder
	for _, child := range node.children {
		out.WriteString(contextWordText(child))
	}
	return out.String()
}

func contextXMindText(ctx context.Context, files map[string][]byte) (string, error) {
	var out contextDocumentText
	topics := 0
	if raw, exists := files["content.json"]; exists {
		if !utf8.Valid(raw) || !contextJSONBudget(raw) {
			return "", errContextDocumentInvalid
		}
		var sheets []map[string]any
		if err := json.Unmarshal(raw, &sheets); err != nil {
			return "", errContextDocumentInvalid
		}
		var visit func(map[string]any, []string, int) error
		visit = func(topic map[string]any, ancestry []string, depth int) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if depth > maxContextDocumentDepth || topics >= maxContextDocumentNodes {
				return errContextDocumentBudget
			}
			title, ok := topic["title"].(string)
			if !ok {
				return errContextDocumentInvalid
			}
			ancestry = append(append([]string{}, ancestry...), title)
			if err := out.add("Topic " + strings.Join(ancestry, " / ") + "\n"); err != nil {
				return err
			}
			topics++
			if notes, ok := topic["notes"].(map[string]any); ok {
				var note string
				switch plain := notes["plain"].(type) {
				case string:
					note = plain
				case map[string]any:
					note, _ = plain["content"].(string)
				}
				if note == "" {
					if rich, ok := notes["rich"].(map[string]any); ok {
						note, _ = rich["text"].(string)
					}
				}
				if note != "" {
					if err := out.add("Notes " + contextQuoted(note) + "\n"); err != nil {
						return err
					}
				}
			}
			if rawChildren, exists := topic["children"]; exists {
				groups, ok := rawChildren.(map[string]any)
				if !ok {
					return errContextDocumentInvalid
				}
				keys := make([]string, 0, len(groups))
				for key := range groups {
					keys = append(keys, key)
				}
				sort.Strings(keys)
				for _, key := range keys {
					children, ok := groups[key].([]any)
					if !ok {
						return errContextDocumentInvalid
					}
					for _, child := range children {
						value, ok := child.(map[string]any)
						if !ok {
							return errContextDocumentInvalid
						}
						if err := visit(value, ancestry, depth+1); err != nil {
							return err
						}
					}
				}
			}
			return nil
		}
		for index, sheet := range sheets {
			name, _ := sheet["title"].(string)
			if name == "" {
				name = "Sheet " + strconv.Itoa(index+1)
			}
			root, ok := sheet["rootTopic"].(map[string]any)
			if !ok {
				return "", errContextDocumentInvalid
			}
			if err := visit(root, []string{name}, 1); err != nil {
				return "", err
			}
		}
	} else {
		root, err := contextXML(ctx, files["content.xml"], "xmap-content")
		if err != nil {
			return "", err
		}
		var visit func(*contextXMLNode, []string) error
		visit = func(topic *contextXMLNode, ancestry []string) error {
			if topic == nil || topic.one("title") == nil {
				return errContextDocumentInvalid
			}
			ancestry = append(append([]string{}, ancestry...), topic.one("title").text())
			if err := out.add("Topic " + strings.Join(ancestry, " / ") + "\n"); err != nil {
				return err
			}
			topics++
			if notes := topic.one("notes"); notes != nil {
				if err := out.add("Notes " + contextQuoted(strings.TrimSpace(notes.text())) + "\n"); err != nil {
					return err
				}
			}
			for _, group := range topic.one("children").all("topics") {
				for _, child := range group.all("topic") {
					if err := visit(child, ancestry); err != nil {
						return err
					}
				}
			}
			return nil
		}
		for index, sheet := range root.all("sheet") {
			name := sheet.one("title").text()
			if name == "" {
				name = "Sheet " + strconv.Itoa(index+1)
			}
			if err := visit(sheet.one("topic"), []string{name}); err != nil {
				return "", err
			}
		}
	}
	if topics == 0 {
		return "", errContextDocumentEmpty
	}
	return out.result()
}

func contextJSONBudget(raw []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	depth, tokens := 0, 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return depth == 0
		}
		if err != nil {
			return false
		}
		tokens++
		if tokens > maxContextDocumentNodes*4 {
			return false
		}
		if delimiter, ok := token.(json.Delim); ok {
			if delimiter == '{' || delimiter == '[' {
				depth++
			} else {
				depth--
			}
			if depth > maxContextDocumentDepth {
				return false
			}
		}
	}
}
