package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type contextXMindWriter struct {
	ctx     context.Context
	archive *contextDocumentArchive
	source  string
	out     contextDocumentText
	topics  int
}

func contextXMindText(ctx context.Context, archive *contextDocumentArchive) (string, error) {
	writer := &contextXMindWriter{ctx: ctx, archive: archive}
	writer.source = "content.xml"
	if _, exists := archive.entries["content.json"]; exists {
		writer.source = "content.json"
	}
	raw, err := archive.part(ctx, writer.source)
	if err != nil {
		return "", err
	}
	if writer.source == "content.json" {
		err = writer.json(raw)
	} else {
		err = writer.xml(raw)
	}
	if err != nil {
		return "", err
	}
	if writer.topics == 0 {
		return "", errContextDocumentEmpty
	}
	// Catalog all entries, including unreferenced resources, without presenting
	// their binary contents as requirements that have been read.
	for _, name := range contextXMindKeys(archive.entries) {
		entry := archive.entries[name]
		status := "not-extracted"
		if name == writer.source {
			status = "parsed-source"
		}
		if err = writer.record("archive entry", name, "", map[string]any{
			"present": true, "sizeBytes": entry.size, "sha256": entry.sha256, "contentStatus": status,
		}); err != nil {
			return "", err
		}
	}
	return writer.out.result()
}

// Records preserve source values, not inferred cases or actions. Locators and
// parent locators identify hierarchy even when a source has no stable ID.
func (writer *contextXMindWriter) record(kind, source, parent string, value any) error {
	if err := writer.ctx.Err(); err != nil {
		return err
	}
	record := map[string]any{"source": source, "value": value}
	if parent != "" {
		record["parent"] = parent
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return errContextDocumentInvalid
	}
	return writer.out.add("XMind " + kind + " " + string(raw) + "\n")
}

func contextXMindKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func contextXMindPointer(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "~", "~0"), "/", "~1")
}

func contextXMindMetadata(value map[string]any, exclude string) map[string]any {
	metadata := make(map[string]any, len(value))
	for key, item := range value {
		if key != exclude {
			metadata[key] = item
		}
	}
	return metadata
}

func (writer *contextXMindWriter) json(raw []byte) error {
	value, err := contextXMindJSON(writer.ctx, raw)
	if err != nil {
		return err
	}
	sheets, ok := value.([]any)
	if !ok {
		return errContextDocumentInvalid
	}
	var visit func(map[string]any, []string, string, string, int) error
	visit = func(topic map[string]any, ancestry []string, source, parent string, depth int) error {
		if err := writer.ctx.Err(); err != nil {
			return err
		}
		if depth > maxContextDocumentDepth || writer.topics >= maxContextDocumentNodes {
			return errContextDocumentBudget
		}
		if rawTitle, exists := topic["title"]; exists {
			title, ok := rawTitle.(string)
			if !ok {
				return errContextDocumentInvalid
			}
			ancestry = append(append([]string{}, ancestry...), title)
			if err := writer.out.add("Topic " + strings.Join(ancestry, " / ") + "\n"); err != nil {
				return err
			}
		}
		writer.topics++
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
				if err := writer.out.add("Notes " + contextQuoted(note) + "\n"); err != nil {
					return err
				}
			}
		}
		if err := writer.record("topic", source, parent, contextXMindMetadata(topic, "children")); err != nil {
			return err
		}
		if rawChildren, exists := topic["children"]; exists {
			groups, ok := rawChildren.(map[string]any)
			if !ok {
				return errContextDocumentInvalid
			}
			childrenSource := source + "/children"
			if err := writer.record("topic children", childrenSource, source, map[string]any{}); err != nil {
				return err
			}
			for _, group := range contextXMindKeys(groups) {
				children, ok := groups[group].([]any)
				if !ok {
					return errContextDocumentInvalid
				}
				groupSource := source + "/children/" + contextXMindPointer(group)
				if err := writer.record("topic group", groupSource, childrenSource, map[string]any{"type": group}); err != nil {
					return err
				}
				for index, child := range children {
					value, ok := child.(map[string]any)
					if !ok {
						return errContextDocumentInvalid
					}
					if err := visit(value, ancestry, groupSource+"/"+strconv.Itoa(index), groupSource, depth+1); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	for index, value := range sheets {
		sheet, ok := value.(map[string]any)
		if !ok {
			return errContextDocumentInvalid
		}
		source := "content.json#/" + strconv.Itoa(index)
		if err := writer.record("sheet", source, "", contextXMindMetadata(sheet, "rootTopic")); err != nil {
			return err
		}
		name, _ := sheet["title"].(string)
		if name == "" {
			name = "Sheet " + strconv.Itoa(index+1)
		}
		root, ok := sheet["rootTopic"].(map[string]any)
		if !ok {
			return errContextDocumentInvalid
		}
		if err := visit(root, []string{name}, source+"/rootTopic", source, 1); err != nil {
			return err
		}
	}
	return writer.jsonReferences(value, "content.json#")
}

// UseNumber retains numeric IDs and metadata exactly, including exponent and
// decimal spelling. Duplicate object keys are ambiguous source data, so reject
// them instead of silently losing one value during map decoding.
func contextXMindJSON(ctx context.Context, raw []byte) (any, error) {
	if !utf8.Valid(raw) {
		return nil, errContextDocumentInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	tokens := 0
	next := func() (json.Token, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		tokens++
		if tokens > maxContextDocumentNodes*4 {
			return nil, errContextDocumentBudget
		}
		return token, nil
	}
	var read func(int) (any, error)
	read = func(depth int) (any, error) {
		token, err := next()
		if err != nil {
			if err == io.EOF {
				return nil, errContextDocumentInvalid
			}
			return nil, err
		}
		delimiter, container := token.(json.Delim)
		if !container {
			return token, nil
		}
		if depth >= maxContextDocumentDepth {
			return nil, errContextDocumentBudget
		}
		var value any
		switch delimiter {
		case '{':
			object := map[string]any{}
			for decoder.More() {
				keyToken, err := next()
				if err != nil {
					return nil, err
				}
				key, ok := keyToken.(string)
				if _, exists := object[key]; !ok || exists {
					return nil, errContextDocumentInvalid
				}
				object[key], err = read(depth + 1)
				if err != nil {
					return nil, err
				}
			}
			value = object
		case '[':
			array := []any{}
			for decoder.More() {
				item, err := read(depth + 1)
				if err != nil {
					return nil, err
				}
				array = append(array, item)
			}
			value = array
		default:
			return nil, errContextDocumentInvalid
		}
		if _, err := next(); err != nil {
			return nil, err
		}
		return value, nil
	}
	value, err := read(0)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == errContextDocumentBudget {
			return nil, err
		}
		return nil, errContextDocumentInvalid
	}
	if _, err = next(); err != io.EOF {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == errContextDocumentBudget {
			return nil, err
		}
		return nil, errContextDocumentInvalid
	}
	return value, nil
}

type contextXMindXMLAttribute struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type contextXMindXMLValue struct {
	Name       string                     `json:"name"`
	Attributes []contextXMindXMLAttribute `json:"attributes,omitempty"`
	Parts      []any                      `json:"parts,omitempty"`
}

func contextXMindXMLName(name xml.Name) string {
	if name.Space == "" {
		return name.Local
	}
	return "{" + name.Space + "}" + name.Local
}

func contextXMindXMLMetadata(ctx context.Context, node *contextXMLNode, exclude string) (contextXMindXMLValue, error) {
	value := contextXMindXMLValue{Name: contextXMindXMLName(node.xmlName)}
	if err := ctx.Err(); err != nil {
		return value, err
	}
	for _, attr := range node.xmlAttrs {
		value.Attributes = append(value.Attributes, contextXMindXMLAttribute{Name: contextXMindXMLName(attr.Name), Value: attr.Value})
	}
	for _, part := range node.parts {
		switch part := part.(type) {
		case string:
			value.Parts = append(value.Parts, part)
		case *contextXMLNode:
			if part.xmlName.Space == node.xmlName.Space && part.name == exclude {
				continue
			}
			child, err := contextXMindXMLMetadata(ctx, part, "")
			if err != nil {
				return value, err
			}
			value.Parts = append(value.Parts, child)
		}
	}
	return value, nil
}

type contextXMindXMLChild struct {
	node   *contextXMLNode
	source string
}

func contextXMindXMLChildren(node *contextXMLNode, source, name string) []contextXMindXMLChild {
	var children []contextXMindXMLChild
	for index, child := range node.children {
		if child.xmlName.Space == node.xmlName.Space && child.name == name {
			children = append(children, contextXMindXMLChild{node: child, source: source + "/children/" + strconv.Itoa(index)})
		}
	}
	return children
}

func (writer *contextXMindWriter) xmlRecord(kind, source, parent string, node *contextXMLNode, exclude string) error {
	value, err := contextXMindXMLMetadata(writer.ctx, node, exclude)
	if err != nil {
		return err
	}
	return writer.record(kind, source, parent, value)
}

func (writer *contextXMindWriter) xml(raw []byte) error {
	root, err := contextXML(writer.ctx, raw, "xmap-content")
	if err != nil {
		return err
	}
	if err = writer.xmlRecord("document", "content.xml#", "", root, "sheet"); err != nil {
		return err
	}
	var visit func(contextXMindXMLChild, []string, string) error
	visit = func(item contextXMindXMLChild, ancestry []string, parent string) error {
		topic, source := item.node, item.source
		titles := contextXMindXMLChildren(topic, source, "title")
		if len(titles) > 1 {
			return errContextDocumentInvalid
		}
		if len(titles) == 1 {
			ancestry = append(append([]string{}, ancestry...), titles[0].node.text())
			if err := writer.out.add("Topic " + strings.Join(ancestry, " / ") + "\n"); err != nil {
				return err
			}
		}
		writer.topics++
		for _, note := range contextXMindXMLChildren(topic, source, "notes") {
			if err := writer.out.add("Notes " + contextQuoted(strings.TrimSpace(note.node.text())) + "\n"); err != nil {
				return err
			}
		}
		if err := writer.xmlRecord("topic", source, parent, topic, "children"); err != nil {
			return err
		}
		for _, children := range contextXMindXMLChildren(topic, source, "children") {
			if err := writer.xmlRecord("topic children", children.source, source, children.node, "topics"); err != nil {
				return err
			}
			for _, group := range contextXMindXMLChildren(children.node, children.source, "topics") {
				if err := writer.xmlRecord("topic group", group.source, children.source, group.node, "topic"); err != nil {
					return err
				}
				for _, child := range contextXMindXMLChildren(group.node, group.source, "topic") {
					if err := visit(child, ancestry, group.source); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	for index, sheet := range contextXMindXMLChildren(root, "content.xml#", "sheet") {
		if err := writer.xmlRecord("sheet", sheet.source, "content.xml#", sheet.node, "topic"); err != nil {
			return err
		}
		var name string
		titles := contextXMindXMLChildren(sheet.node, sheet.source, "title")
		if len(titles) == 1 {
			name = titles[0].node.text()
		}
		if name == "" {
			name = "Sheet " + strconv.Itoa(index+1)
		}
		topics := contextXMindXMLChildren(sheet.node, sheet.source, "topic")
		if len(topics) != 1 {
			return errContextDocumentInvalid
		}
		if err := visit(topics[0], []string{name}, sheet.source); err != nil {
			return err
		}
	}
	return writer.xmlReferences(root, "content.xml#")
}

func (writer *contextXMindWriter) jsonReferences(value any, source string) error {
	if err := writer.ctx.Err(); err != nil {
		return err
	}
	switch value := value.(type) {
	case map[string]any:
		for _, key := range contextXMindKeys(value) {
			location := source + "/" + contextXMindPointer(key)
			if target, ok := value[key].(string); ok && (key == "href" || key == "src" || key == "image" || strings.HasPrefix(target, "xap:")) {
				if err := writer.reference(location, target); err != nil {
					return err
				}
			} else if err := writer.jsonReferences(value[key], location); err != nil {
				return err
			}
		}
	case []any:
		for index, item := range value {
			if err := writer.jsonReferences(item, source+"/"+strconv.Itoa(index)); err != nil {
				return err
			}
		}
	case string:
		if strings.HasPrefix(value, "xap:") {
			return writer.reference(source, value)
		}
	}
	return nil
}

func (writer *contextXMindWriter) xmlReferences(node *contextXMLNode, source string) error {
	for index, attr := range node.xmlAttrs {
		if attr.Name.Local == "href" || attr.Name.Local == "src" || strings.HasPrefix(attr.Value, "xap:") {
			if err := writer.reference(source+"/attributes/"+strconv.Itoa(index), attr.Value); err != nil {
				return err
			}
		}
	}
	for index, child := range node.children {
		if err := writer.xmlReferences(child, source+"/children/"+strconv.Itoa(index)); err != nil {
			return err
		}
	}
	return writer.ctx.Err()
}

func (writer *contextXMindWriter) reference(source, target string) error {
	value := map[string]any{"target": target, "contentStatus": "unavailable"}
	uri, err := url.Parse(target)
	if err != nil {
		value["kind"] = "invalid-reference"
		return writer.record("reference", source, "", value)
	}
	if strings.EqualFold(uri.Scheme, "xmind") {
		value["kind"] = "xmind-reference"
		if uri.Opaque == "" && uri.Path == "" && uri.Host == "" && uri.Fragment != "" {
			value["kind"] = "object-hyperlink"
		}
		value["fragment"] = uri.Fragment
		value["resolution"] = "not-followed"
		value["contentStatus"] = "not-extracted"
		return writer.record("reference", source, "", value)
	}
	if uri.Scheme != "" && !strings.EqualFold(uri.Scheme, "xap") || uri.Host != "" {
		value["kind"] = "external-reference"
		value["resolution"] = "not-fetched"
		return writer.record("reference", source, "", value)
	}
	value["kind"] = "archive-reference"
	if uri.Scheme == "" {
		value["kind"] = "relative-reference"
	}
	entryName := uri.Path
	if uri.Opaque != "" {
		entryName, err = url.PathUnescape(uri.Opaque)
	}
	entryName = strings.TrimPrefix(entryName, "/")
	if err != nil || entryName == "" || entryName == "." || path.Clean(entryName) != entryName || strings.HasPrefix(entryName, "/") || entryName == ".." || strings.HasPrefix(entryName, "../") || strings.ContainsAny(entryName, "\\:\x00") || uri.RawQuery != "" || uri.Fragment != "" {
		value["resolution"] = "unresolved"
		return writer.record("reference", source, "", value)
	}
	value["archiveEntry"] = entryName
	entry, present := writer.archive.entries[entryName]
	value["present"] = present
	if present {
		value["sizeBytes"], value["sha256"] = entry.size, entry.sha256
		value["contentStatus"] = "not-extracted"
		if entryName == writer.source {
			value["contentStatus"] = "parsed-source"
		}
	}
	return writer.record("reference", source, "", value)
}
