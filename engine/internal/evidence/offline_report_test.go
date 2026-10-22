package evidence

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func offlineEmbedded(t *testing.T, html []byte, id string) []byte {
	t.Helper()
	pattern := regexp.MustCompile(`<script id="` + regexp.QuoteMeta(id) + `" type="application/octet-stream">([^<]*)</script>`)
	match := pattern.FindSubmatch(html)
	if len(match) != 2 {
		t.Fatalf("missing embedded %s", id)
	}
	decoded, err := base64.StdEncoding.DecodeString(string(match[1]))
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestOfflineReportPreservesExactJSONWithoutHTMLInjection(t *testing.T) {
	report := []byte("{\n  \"run\": {\"verdict\": {\"headline\": \"incomplete\"}}, \"title\": \"</script><img src=x onerror=alert(1)> 中文 \\u2028\", \"value\": 9007199254740993\n}\n")
	html := offlineReportHTML(report, nil)
	if !bytes.Equal(offlineEmbedded(t, html, "report-data"), report) {
		t.Fatal("report bytes changed during embedding")
	}
	if bytes.Contains(html, []byte("<img src=x")) || bytes.Contains(html, []byte("9007199254740993")) {
		t.Fatal("report content escaped its base64 container")
	}
	if bytes.Contains(html, []byte("__VILOX_REPORT_BASE64__")) || bytes.Contains(html, []byte("__VILOX_FILES_BASE64__")) {
		t.Fatal("unresolved template marker")
	}
	for _, expected := range []string{"default-src 'none'", "base-uri 'none'", "form-action 'none'", `href="report.json" download`, `href="manifest.json" download`} {
		if !bytes.Contains(html, []byte(expected)) {
			t.Fatalf("missing offline boundary %q", expected)
		}
	}
}

func TestOfflineReportOnlyIndexesActualSafeEvidenceEntries(t *testing.T) {
	hash := strings.Repeat("a", 64)
	entries := map[string]string{
		"report.json":                          hash,
		"manifest.json":                        hash,
		"evidence/ev_included_1":               hash,
		"evidence/ev_second-2":                 strings.Repeat("b", 64),
		"evidence/ev_bad_hash":                 "not-a-content-hash",
		"evidence/ev_upper_hash":               strings.Repeat("A", 64),
		"evidence/ev_nested/other":             hash,
		"evidence/ev_../outside":               hash,
		"evidence/ev_x?query":                  hash,
		"evidence/ev_x#fragment":               hash,
		"evidence/ev_%2e%2e":                   hash,
		"evidence\\ev_backslash":               hash,
		"evidence/ev_<script>":                 hash,
		"//remote.example/ev_x":                hash,
		"https://remote.example/evidence/ev_x": hash,
	}
	report := []byte(`{"evidenceManifest":[{"evidenceId":"ev_missing","availability":"available"}]}`)
	html := offlineReportHTML(report, entries)
	var index map[string]string
	if err := json.Unmarshal(offlineEmbedded(t, html, "files-data"), &index); err != nil {
		t.Fatal(err)
	}
	if len(index) != 2 || index["evidence/ev_included_1"] != hash || index["evidence/ev_second-2"] != strings.Repeat("b", 64) {
		t.Fatalf("unexpected downloadable files: %#v", index)
	}
	if _, ok := index["evidence/ev_missing"]; ok {
		t.Fatal("report metadata invented an included file")
	}
	if !bytes.Equal(html, offlineReportHTML(report, entries)) {
		t.Fatal("same report and archive index produced different HTML")
	}
}

func TestOfflineReportDoesNotSubstituteMissingOrInvalidReport(t *testing.T) {
	for _, report := range [][]byte{nil, []byte("null"), []byte("{not JSON}")} {
		html := offlineReportHTML(report, nil)
		if !bytes.Equal(offlineEmbedded(t, html, "report-data"), report) {
			t.Fatalf("invalid report was silently replaced: %q", report)
		}
		if string(offlineEmbedded(t, html, "files-data")) != "{}" {
			t.Fatal("empty archive index should remain empty")
		}
	}
}
