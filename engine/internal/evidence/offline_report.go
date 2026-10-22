package evidence

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
)

//go:embed offline_report.html
var offlineReportTemplate string

var offlineEvidenceName = regexp.MustCompile(`^evidence/ev_[A-Za-z0-9_-]{1,160}$`)
var offlineEvidenceHash = regexp.MustCompile(`^[a-f0-9]{64}$`)

// offlineReportHTML presents the already sealed report. The embedded index is
// limited to evidence files actually written to this archive; report metadata
// alone never grants a download link. Base64 keeps all report content out of
// the HTML and JavaScript grammars, including when it contains closing tags.
func offlineReportHTML(report []byte, entries map[string]string) []byte {
	files := make(map[string]string)
	for name, hash := range entries {
		if offlineEvidenceName.MatchString(name) && offlineEvidenceHash.MatchString(hash) {
			files[name] = hash
		}
	}
	index, _ := json.Marshal(files)
	return []byte(strings.NewReplacer(
		"__VILOX_REPORT_BASE64__", base64.StdEncoding.EncodeToString(report),
		"__VILOX_FILES_BASE64__", base64.StdEncoding.EncodeToString(index),
	).Replace(offlineReportTemplate))
}
