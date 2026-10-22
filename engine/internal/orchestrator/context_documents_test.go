package orchestrator

import (
	"archive/zip"
	"bytes"
	"context"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/workersup"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func contextZIPFixture(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var raw bytes.Buffer
	writer := zip.NewWriter(&raw)
	keys := make([]string, 0, len(files))
	for name := range files {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		entry, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write([]byte(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}

func contextXLSXFixture() map[string]string {
	return map[string]string{
		"xl/workbook.xml":            `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Search" sheetId="1" r:id="rId1"/><sheet name="Second" sheetId="2" r:id="rId2"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Target="/xl/worksheets/sheet2.xml"/></Relationships>`,
		"xl/sharedStrings.xml":       `<sst><si><t>Search &amp; verify</t></si><si><r><t>Rich </t></r><r><t>text</t></r><rPh><t>phonetic must not replace the cell</t></rPh></si></sst>`,
		"xl/worksheets/sheet1.xml":   `<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="inlineStr"><is><t>中文</t></is></c><c r="D1" t="s"><v>1</v></c></row><row r="3"><c r="A3"><v>9007199254740993</v></c><c r="B3"><f>1+1</f><v>2</v></c><c r="C3" t="b"><v>1</v></c><c r="D3" t="str"><v></v></c><c r="E3"><f>HYPERLINK("https://never-fetch.example.test")</f></c></row></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml":   `<worksheet><sheetData><row r="2"><c r="B2" t="inlineStr"><is><r><t>Second </t></r><r><t>sheet</t></r></is></c></row></sheetData></worksheet>`,
	}
}

func TestContextDocumentsCSVPreservesCellsRowsAndQuotedContent(t *testing.T) {
	raw := []byte("\uFEFFname,expected,empty\r\n\"a,b\",\"line1\nline2\",\r\n\r\n\"a\"\"b\",end")
	text, err := contextAttachmentText(context.Background(), "requirements.CSV", raw)
	if err != nil {
		t.Fatal(err)
	}
	want := "CSV row 1\nA1: \"name\"\nB1: \"expected\"\nC1: \"empty\"\nCSV row 2\nA2: \"a,b\"\nB2: \"line1\\nline2\"\nC2: \"\"\nCSV row 3\nA3: \"\"\nCSV row 4\nA4: \"a\\\"b\"\nB4: \"end\"\n"
	if text != want {
		t.Fatalf("CSV row/cell content lost\ngot %s\nwant %s", text, want)
	}
}

func TestContextDocumentsXLSXReadsSheetsRichStringsAndCachedValues(t *testing.T) {
	text, err := contextAttachmentText(context.Background(), "requirements.xlsx", contextZIPFixture(t, contextXLSXFixture()))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`Sheet "Search"`, `A1: "Search \u0026 verify"`, `C1: "中文"`, `D1: "Rich text"`, `A3: "9007199254740993"`, `B3: "2" [formula cached value; not executed]`, `D3: ""`, `E3: "" [formula; no cached value; not executed]`, `Sheet "Second"`, `B2: "Second sheet"`} {
		if !strings.Contains(text, want) {
			t.Fatal("missing actual spreadsheet cell", want, text)
		}
	}
	if strings.Contains(text, "phonetic") || strings.Contains(text, "never-fetch") {
		t.Fatal("phonetic metadata or executable formula became a cell value", text)
	}
}

func TestContextDocumentsDOCXPreservesParagraphAndTablePosition(t *testing.T) {
	xml := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Requirement </w:t></w:r><w:r><w:t>A &amp; B</w:t><w:tab/><w:t>tail</w:t><w:br/><w:t>next</w:t></w:r></w:p><w:tbl><w:tr><w:tc><w:p><w:r><w:t>Search</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Empty result</w:t></w:r></w:p><w:p><w:r><w:t>Keep query</w:t></w:r></w:p></w:tc></w:tr></w:tbl></w:body></w:document>`
	text, err := contextAttachmentText(context.Background(), "requirements.docx", contextZIPFixture(t, map[string]string{"word/document.xml": xml}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"Requirement A \u0026 B\ttail\nnext"`, `Table row 1 cell 1: "Search"`, `Table row 1 cell 2: "Empty result"`, `Table row 1 cell 2: "Keep query"`} {
		if !strings.Contains(text, want) {
			t.Fatal("lost Word content or position", want, text)
		}
	}
}

func TestContextDocumentsXMindSupportsJSONAndXMLTopicsAndNotes(t *testing.T) {
	for _, fixture := range []struct {
		name, source string
	}{
		{"content.json", `[{"title":"Search","rootTopic":{"title":"Root","notes":{"plain":{"content":"Verify empty results"}},"children":{"attached":[{"title":"Submit","children":{"attached":[{"title":"Keep query"}]} }],"detached":[{"title":"Network error"}]}}}]`},
		{"content.xml", `<xmap-content xmlns="urn:xmind:xmap:xmlns:content:2.0"><sheet><title>Search</title><topic><title>Root</title><notes><plain>Verify empty results</plain></notes><children><topics type="attached"><topic><title>Submit</title><children><topics><topic><title>Keep query</title></topic></topics></children></topic></topics><topics type="detached"><topic><title>Network error</title></topic></topics></children></topic></sheet></xmap-content>`},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			text, err := contextAttachmentText(context.Background(), "requirements.xmind", contextZIPFixture(t, map[string]string{fixture.name: fixture.source}))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"Topic Search / Root\n", "Topic Search / Root / Submit\n", "Topic Search / Root / Submit / Keep query\n", "Topic Search / Root / Network error\n", `Notes "Verify empty results"`} {
				if !strings.Contains(text, want) {
					t.Fatal("lost XMind topic or notes", want, text)
				}
			}
		})
	}
}

func TestContextDocumentsRejectMalformedAndUntrustworthyArchives(t *testing.T) {
	brokenCRC := contextZIPFixture(t, map[string]string{"word/document.xml": `<document><body><p><t>Read me</t></p></body></document>`})
	central := bytes.Index(brokenCRC, []byte("PK\x01\x02"))
	brokenCRC[central+16] ^= 0xff
	encrypted := contextZIPFixture(t, map[string]string{"content.json": `[]`})
	central = bytes.Index(encrypted, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint16(encrypted[central+8:], binary.LittleEndian.Uint16(encrypted[central+8:])|1)
	for _, fixture := range []struct {
		name string
		raw  []byte
	}{
		{"invalid-utf8.csv", []byte{0xff}},
		{"nul.csv", []byte("a\x00b")},
		{"bad-quotes.csv", []byte(`"unclosed`)},
		{"trailing-quote.csv", []byte(`"closed"trailing`)},
		{"inside-quote.csv", []byte(`a"b`)},
		{"binary.csv", []byte("PK\x03\x04not a CSV document")},
		{"broken.docx", []byte("not a ZIP")},
		{"checksum.docx", brokenCRC},
		{"encrypted.xmind", encrypted},
		{"missing.docx", contextZIPFixture(t, map[string]string{"other.xml": "text"})},
		{"escape.docx", contextZIPFixture(t, map[string]string{"../word/document.xml": "text"})},
		{"dtd.docx", contextZIPFixture(t, map[string]string{"word/document.xml": `<!DOCTYPE document [<!ENTITY secret SYSTEM "file:///etc/passwd">]><document><body><p><t>&secret;</t></p></body></document>`})},
		{"malformed.docx", contextZIPFixture(t, map[string]string{"word/document.xml": `<document><body></document>`})},
		{"empty.xmind", contextZIPFixture(t, map[string]string{"content.json": `[]`})},
		{"invalid-json.xmind", contextZIPFixture(t, map[string]string{"content.json": `[{"rootTopic":{`})},
		{"no-fallback.xmind", contextZIPFixture(t, map[string]string{"content.json": `broken`, "content.xml": `<xmap-content><sheet><topic><title>Must not silently use this</title></topic></sheet></xmap-content>`})},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			text, err := contextAttachmentText(context.Background(), fixture.name, fixture.raw)
			if err == nil || text != "" {
				t.Fatal("damaged requirement returned partial planner text", text, err)
			}
		})
	}
}

func TestContextDocumentsRejectInvalidSpreadsheetCoordinatesAndRelationships(t *testing.T) {
	for _, fixture := range []struct {
		name, file, value string
	}{
		{"external-sheet", "xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="rId1" TargetMode="External" Target="https://never-fetch.example.test"/></Relationships>`},
		{"escape-sheet", "xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="rId1" Target="../../outside.xml"/></Relationships>`},
		{"shared-out-of-range", "xl/worksheets/sheet1.xml", `<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>99</v></c></row></sheetData></worksheet>`},
		{"shared-noninteger", "xl/worksheets/sheet1.xml", `<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>+1</v></c></row></sheetData></worksheet>`},
		{"wrong-row", "xl/worksheets/sheet1.xml", `<worksheet><sheetData><row r="1"><c r="A2"><v>wrong position</v></c></row></sheetData></worksheet>`},
		{"duplicate-cache", "xl/worksheets/sheet1.xml", `<worksheet><sheetData><row r="1"><c r="A1"><v>one</v><v>two</v></c></row></sheetData></worksheet>`},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			files := contextXLSXFixture()
			files[fixture.file] = fixture.value
			if text, err := contextAttachmentText(context.Background(), "bad.xlsx", contextZIPFixture(t, files)); err == nil || text != "" {
				t.Fatal("invalid spreadsheet produced partial text", text, err)
			}
		})
	}
}

func TestContextDocumentsArchiveAndOutputBudgets(t *testing.T) {
	many := map[string]string{}
	for index := 0; index <= maxContextArchiveEntries; index++ {
		many["entry-"+strconv.Itoa(index)] = ""
	}
	for _, fixture := range []struct {
		name  string
		files map[string]string
	}{
		{"entry-count", many},
		{"single-inflated", map[string]string{"oversized": strings.Repeat("x", maxContextBytes+1)}},
		{"total-inflated", map[string]string{"one": strings.Repeat("x", maxContextBytes/2), "two": strings.Repeat("x", maxContextBytes/2+1)}},
		{"text-output", map[string]string{"word/document.xml": `<document><body><p><t>` + strings.Repeat("x", maxContextFileBytes) + `</t></p></body></document>`}},
		{"xml-depth", map[string]string{"word/document.xml": `<document><body>` + strings.Repeat(`<p>`, maxContextDocumentDepth) + "text" + strings.Repeat(`</p>`, maxContextDocumentDepth) + `</body></document>`}},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			text, err := contextAttachmentText(context.Background(), "budget.docx", contextZIPFixture(t, fixture.files))
			if !errors.Is(err, errContextDocumentBudget) || text != "" {
				t.Fatal("document budget bypassed", err)
			}
		})
	}
}

func TestContextDocumentsLoadContextKeepsOriginalHashesRedactionAndKnowledge(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	w, err := o.Workspace(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	w.Policy["secretRefs"] = []string{"keychain:vilox/document-token"}
	if err = o.Privacy.Keys.Set("secret/document-token", []byte("private-doc-token")); err != nil {
		t.Fatal(err)
	}
	if err = o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(w.Root, ".knowledge"), 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"requirements.csv":       []byte("action,expected\nSearch,private-doc-token\n"),
		"requirements.xlsx":      contextZIPFixture(t, contextXLSXFixture()),
		"requirements.docx":      contextZIPFixture(t, map[string]string{"word/document.xml": `<document><body><p><t>Word requirement</t></p></body></document>`}),
		"requirements.xmind":     contextZIPFixture(t, map[string]string{"content.json": `[{"title":"Search","rootTopic":{"title":"Empty result"}}]`}),
		".knowledge/search.md":   []byte("Keep the existing code-knowledge convention."),
		".knowledge/ignored.csv": []byte("not,an explicit attachment\n"),
	}
	for name, raw := range files {
		if err = os.WriteFile(filepath.Join(w.Root, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	bundle, err := o.LoadContext(ctx, "w", []string{"requirements.csv", "requirements.xlsx", "requirements.docx", "requirements.xmind"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Documents) != 5 {
		t.Fatal("explicit documents or existing knowledge behavior changed", bundle)
	}
	for _, document := range bundle.Documents {
		if document.SHA256 != workersup.Hash(files[document.Path]) || document.Text == "" || strings.Contains(document.Text, "private-doc-token") || strings.HasSuffix(document.Path, "ignored.csv") {
			t.Fatal("source hash, text or redaction was lost", document)
		}
		if document.Path == "requirements.csv" && !strings.Contains(document.Text, "[redacted]") {
			t.Fatal("attachment did not pass through the workspace privacy snapshot")
		}
	}
	canonical, _ := json.Marshal(bundle.Documents)
	if bundle.Digest != privacy.Hash(canonical) {
		t.Fatal("extracted text did not enter the canonical context digest")
	}
	// The new binary format support is explicit-source-only; scanning the
	// knowledge convention must not begin ingesting spreadsheets implicitly.
	if onlyKnowledge, err := o.LoadContext(ctx, "w", nil, nil); err != nil || len(onlyKnowledge.Documents) != 1 || onlyKnowledge.Documents[0].Path != ".knowledge/search.md" {
		t.Fatal("default knowledge scan changed", onlyKnowledge, err)
	}
}

func TestContextDocumentsLoadContextRejectsEscapesRawAndTextBudgets(t *testing.T) {
	for _, scenario := range []string{"symlink", "raw-file", "raw-total", "text-total", "file-count"} {
		t.Run(scenario, func(t *testing.T) {
			o, _ := verificationFixture(t)
			w, err := o.Workspace(context.Background(), "w")
			if err != nil {
				t.Fatal(err)
			}
			var refs []string
			if scenario == "symlink" {
				outside := filepath.Join(t.TempDir(), "outside.csv")
				if err = os.WriteFile(outside, []byte("outside,requirement\n"), 0600); err != nil {
					t.Fatal(err)
				}
				if err = os.Symlink(outside, filepath.Join(w.Root, "escape.csv")); err != nil {
					t.Fatal(err)
				}
				refs = []string{"escape.csv"}
			} else {
				count, size, suffix := 1, maxContextFileBytes+1, ".txt"
				switch scenario {
				case "raw-total":
					count, size = 9, maxContextFileBytes
				case "text-total":
					count, size, suffix = 9, 480<<10, ".docx"
				case "file-count":
					count, size = maxContextFiles+1, 1
				}
				for index := 0; index < count; index++ {
					name := "document-" + strconv.Itoa(index) + suffix
					raw := []byte(strings.Repeat("x", size))
					if suffix == ".docx" {
						raw = contextZIPFixture(t, map[string]string{"word/document.xml": `<document><body><p><t>` + string(raw) + `</t></p></body></document>`})
					}
					if err = os.WriteFile(filepath.Join(w.Root, name), raw, 0600); err != nil {
						t.Fatal(err)
					}
					refs = append(refs, name)
				}
			}
			bundle, err := o.LoadContext(context.Background(), "w", refs, nil)
			if err == nil || len(bundle.Documents) != 0 || bundle.Digest != "" {
				t.Fatal("failed import returned partial planner context", bundle, err)
			}
		})
	}
}

type contextRevisionKeys struct {
	privacy.KeyStore
	hook func()
}

func (keys *contextRevisionKeys) Get(name string) ([]byte, error) {
	if name == "secret/revision-fixture" && keys.hook != nil {
		hook := keys.hook
		keys.hook = nil
		hook()
	}
	return keys.KeyStore.Get(name)
}

func TestContextDocumentsRetainsPrivacyRevisionAndCancellationChecks(t *testing.T) {
	o, _ := verificationFixture(t)
	w, err := o.Workspace(context.Background(), "w")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(w.Root, "requirement.csv")
	if err = os.WriteFile(path, []byte("action,expected\nSearch,empty\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w.Policy["secretRefs"] = []string{"keychain:vilox/revision-fixture"}
	if err = o.Store.Put(context.Background(), "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	if err = o.Privacy.Keys.Set("secret/revision-fixture", []byte("fixture-private-value")); err != nil {
		t.Fatal(err)
	}
	keys := &contextRevisionKeys{KeyStore: o.Privacy.Keys, hook: func() {
		w.Name = "a concurrent workspace revision"
		if err := o.Store.Put(context.Background(), "workspace", "w", "w", w); err != nil {
			t.Fatal(err)
		}
	}}
	o.Privacy.Keys = keys
	bundle, err := o.LoadContext(context.Background(), "w", []string{"requirement.csv"}, nil)
	if err == nil || err.Error() != "WORKSPACE_PRIVACY_POLICY_CHANGED" || len(bundle.Documents) != 0 {
		t.Fatal("attachment read bypassed the original privacy revision guard", bundle, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if text, err := contextAttachmentText(ctx, "requirement.csv", []byte("test,value")); !errors.Is(err, context.Canceled) || text != "" {
		t.Fatal("canceled attachment parsing returned text", text, err)
	}
}
