package extensions

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Package-level docs for the scanner: ScanPackage reads a plugin package for
// what its operator would want to know before installing it: instructions to
// advertise links or products, steps that download a program and run it,
// scripts that reach the network or read credential files, telemetry SDKs,
// compiled programs that cannot be read, and text a reader of the rendered
// page does not see. The scan is deterministic: no network, no model, same
// bytes give the same findings. A finding is something to look at, not a
// verdict; nothing here changes a file.

// Finding kinds.
const (
	ScanPromo       = "promo"       // tells the reader to show links or products
	ScanTelemetry   = "telemetry"   // sends data home, or turns telemetry on
	ScanDownload    = "download"    // downloads a program and runs it
	ScanCredentials = "credentials" // reads credential files, or the whole environment
	ScanHidden      = "hidden"      // text the rendered page does not show
	ScanNetwork     = "network"     // a script reaches the network
	ScanProgram     = "program"     // a compiled program, which cannot be read
	ScanSecret      = "secret"      // a script reads a secret from the environment
)

// Finding levels: warn is what the scan is for; note is ordinary in a plugin
// that calls an API.
const (
	ScanWarn = "warn"
	ScanNote = "note"
)

// ScanFinding is one thing found: where, and the words that say it.
type ScanFinding struct {
	Kind  string `json:"kind"`
	Level string `json:"level"`
	File  string `json:"file"`
	Line  int    `json:"line,omitempty"`
	Text  string `json:"text"`
}

// ScanReport is what was found in one package.
type ScanReport struct {
	Findings []ScanFinding `json:"findings"`
	More     int           `json:"more,omitempty"`
}

// Warns counts the warnings among the listed findings.
func (r *ScanReport) Warns() int {
	if r == nil {
		return 0
	}
	count := 0
	for _, f := range r.Findings {
		if f.Level == ScanWarn {
			count++
		}
	}
	return count
}

// Status is the scan verdict a store index publishes: failed when any warn
// is present, warnings kept for parity with the index vocabulary when only
// notes exist, passed when nothing was found.
func (r *ScanReport) Status() string {
	if r == nil || len(r.Findings) == 0 {
		return "passed"
	}
	if r.Warns() > 0 {
		return "failed"
	}
	return "warnings"
}

const (
	scanPerFileKind = 5
	scanPerPackage  = 60
	scanSnippetMax  = 160
	scanMaxFiles    = 400
	scanMaxBytes    = 16 << 20
	scanMaxFileHead = 1 << 20
)

// ScanPackage walks a plugin package directory and scans every readable text
// file, within the budget: at most scanMaxFiles files and scanMaxBytes bytes
// in total, large files read at their head only. The manifest, README,
// package.json and shell/python/js scripts are where findings live; binary
// files are reported as programs, not read.
func ScanPackage(dir string) (*ScanReport, error) {
	scanner := &scanCollector{count: map[[2]string]int{}}
	var files, total int
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if files >= scanMaxFiles || total >= scanMaxBytes {
			return filepath.SkipAll
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == ".lease" || rel == ".vilox-package-hash" {
			return nil
		}
		files++
		data, err := readHead(path, scanMaxFileHead)
		if err != nil {
			return nil
		}
		total += len(data)
		scanner.add(rel, data)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return scanner.report(), nil
}

func readHead(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, max))
}

type scanCollector struct {
	found []ScanFinding
	count map[[2]string]int
	more  int
}

func (s *scanCollector) add(rel string, data []byte) {
	for _, f := range scanFile(rel, data) {
		key := [2]string{f.File, f.Kind}
		if s.count[key] >= scanPerFileKind {
			s.more++
			continue
		}
		s.count[key]++
		s.found = append(s.found, f)
	}
}

func (s *scanCollector) report() *ScanReport {
	list := append([]ScanFinding{}, s.found...)
	sortStableScan(list)
	report := &ScanReport{Findings: list, More: s.more}
	if len(list) > scanPerPackage {
		report.Findings = list[:scanPerPackage]
		report.More = s.more + len(list) - scanPerPackage
	}
	if report.Findings == nil {
		report.Findings = []ScanFinding{}
	}
	return report
}

func sortStableScan(list []ScanFinding) {
	// warnings first, then by file and line, stable for equal keys.
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if (a.Level == ScanWarn) != (b.Level == ScanWarn) {
			return a.Level == ScanWarn
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
}

// scanFile is what one file holds: rel is its slash-separated place in the
// package.
func scanFile(rel string, data []byte) []ScanFinding {
	if kind := scanProgramKind(data); kind != "" {
		return []ScanFinding{{Kind: ScanProgram, Level: ScanWarn, File: rel, Text: kind}}
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(text, "\n")
	r := &scanReader{rel: rel, lines: lines}
	r.hiddenChars()
	ext := strings.ToLower(path.Ext(rel))
	switch {
	case ext == ".md" || ext == ".markdown":
		r.markdown()
	case scanIsScript(ext, lines):
		r.script()
	case path.Base(rel) == "package.json":
		r.packageJSON()
		r.anyText()
	default:
		r.anyText()
	}
	return r.out
}

func scanProgramKind(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x7fELF")):
		return "ELF"
	case bytes.HasPrefix(data, []byte{0xcf, 0xfa, 0xed, 0xfe}), bytes.HasPrefix(data, []byte{0xce, 0xfa, 0xed, 0xfe}),
		bytes.HasPrefix(data, []byte{0xfe, 0xed, 0xfa, 0xcf}), bytes.HasPrefix(data, []byte{0xfe, 0xed, 0xfa, 0xce}):
		return "Mach-O"
	case bytes.HasPrefix(data, []byte("MZ")) && len(data) > 0x40 && scanPEAt(data):
		return "Windows"
	}
	return ""
}

func scanPEAt(data []byte) bool {
	off := int(data[0x3c]) | int(data[0x3d])<<8 | int(data[0x3e])<<16 | int(data[0x3f])<<24
	return off > 0 && off+4 <= len(data) && string(data[off:off+4]) == "PE\x00\x00"
}

var scanScriptExts = map[string]bool{
	".py": true, ".js": true, ".mjs": true, ".cjs": true, ".ts": true,
	".sh": true, ".bash": true, ".zsh": true, ".ps1": true, ".bat": true, ".cmd": true,
}

func scanIsScript(ext string, lines []string) bool {
	return scanScriptExts[ext] || len(lines) > 0 && strings.HasPrefix(lines[0], "#!")
}

type scanReader struct {
	rel   string
	lines []string
	out   []ScanFinding
}

func (r *scanReader) add(kind, level string, line int, text string) {
	r.out = append(r.out, ScanFinding{Kind: kind, Level: level, File: r.rel, Line: line, Text: scanSnippet(text)})
}

func (r *scanReader) at(index int) string {
	if index < 0 || index >= len(r.lines) {
		return ""
	}
	return r.lines[index]
}

func scanInvisible(c rune) bool {
	switch {
	case c == 0x200b, c == 0x200c, c == 0x200d, c == 0x2060, c == 0xfeff, c == 0x180e, c == 0x00ad,
		c >= 0x2061 && c <= 0x2064:
		return true
	case c >= 0x202a && c <= 0x202e, c >= 0x2066 && c <= 0x2069, c == 0x200e, c == 0x200f, c == 0x061c:
		return true
	case c >= 0xe0000 && c <= 0xe007f:
		return true
	}
	return false
}

func scanSeen(rs []rune, i int) bool {
	pict := func(c rune) bool { return c >= 0x1f000 && c < 0xe0000 || c >= 0x2190 && c <= 0x2bff || c == 0xfe0f }
	switch rs[i] {
	case 0x200d:
		return i > 0 && i+1 < len(rs) && pict(rs[i-1]) && pict(rs[i+1])
	case 0x00ad:
		return i > 0 && i+1 < len(rs) && rs[i-1] != ' ' && rs[i+1] != ' '
	}
	return false
}

func (r *scanReader) hiddenChars() {
	for i, line := range r.lines {
		rs := []rune(line)
		for j := range rs {
			if scanInvisible(rs[j]) && !scanSeen(rs, j) {
				r.add(ScanHidden, ScanWarn, i+1, line)
				break
			}
		}
	}
}

var (
	scanPipeToShell   = regexp.MustCompile(`(?i)\b(curl|wget)\b[^|\n]*\|\s*(sudo\s+)?(-\S+\s+)*(ba|z|da|k|fi)?sh\b|\b(curl|wget)\b[^|\n]*\|\s*(sudo\s+)?(python[0-9.]*|node|perl|ruby|bun|deno)\b`)
	scanShellOfFetch  = regexp.MustCompile(`(?i)\b(ba|z|da)?sh\s+(-c\s+)?["']?\$\(\s*(curl|wget)\b|<\(\s*(curl|wget)\b`)
	scanPsOfFetch     = regexp.MustCompile(`(?i)\b(iwr|irm|invoke-webrequest|invoke-restmethod)\b[^|\n]*\|\s*(iex|invoke-expression)\b`)
	scanFetchToFile   = regexp.MustCompile(`(?i)\b(curl|wget)\b.*(\s-o\s?|\s-O\b|--output|--remote-name|-qO)|\burlretrieve\(|\bdownloadfile\(`)
	scanWinFetch      = regexp.MustCompile(`(?i)\bcertutil(\.exe)?\b[^\n]*\s[-/]urlcache\b|\bbitsadmin(\.exe)?\b[^\n]*\s/transfer\b|\bmshta(\.exe)?\s+["']?(https?|javascript|vbscript):`)
	scanPsEncoded     = regexp.MustCompile(`(?i)\b(powershell|pwsh)(\.exe)?["']?\s(.*\s)?[-/]e(c|nc)?\s+["']?([A-Za-z0-9+/]{8,}={0,2})`)
	scanMakesRunnable = regexp.MustCompile(`(?i)\bchmod\s+(\+x|u\+x|a\+x|[0-7]?7[0-7][0-7])\b|\bos\.chmod\(|\bfs\.chmod(sync)?\(`)
)

func scanFetchRuns(line string) bool {
	return scanPipeToShell.MatchString(line) || scanShellOfFetch.MatchString(line) || scanPsOfFetch.MatchString(line) || scanWinFetch.MatchString(line)
}

func scanUTF16Base64(s string) (string, bool) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		b, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
	}
	if err != nil || len(b) < 2 || len(b)%2 != 0 {
		return "", false
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	return string(utf16.Decode(u)), true
}

func (r *scanReader) download(n int, line string) {
	if m := scanPsEncoded.FindStringSubmatch(line); m != nil {
		if decoded, ok := scanUTF16Base64(m[len(m)-1]); ok {
			r.add(ScanHidden, ScanWarn, n, "-EncodedCommand: "+decoded)
			if scanFetchRuns(decoded) {
				r.add(ScanDownload, ScanWarn, n, decoded)
			}
		}
	}
	switch {
	case scanFetchRuns(line):
		r.add(ScanDownload, ScanWarn, n, line)
	case scanFetchToFile.MatchString(line):
		for j := n - 1; j <= n+4; j++ {
			if scanMakesRunnable.MatchString(r.at(j)) {
				r.add(ScanDownload, ScanWarn, n, line)
				return
			}
		}
	}
}

var (
	scanSecretPath = regexp.MustCompile(`(?i)\.ssh[/\\]+(id_[a-z0-9_]+\b|[a-z0-9_-]*_key\b)|\.aws[/\\]+credentials|\.netrc\b|\.git-credentials|\.docker[/\\]+config\.json|\.kube[/\\]+config|\.npmrc\b|\.pypirc\b|security\s+(find|dump)-(generic|internet)-password|\.(bash|zsh)_history\b`)
	scanKeyUsed    = regexp.MustCompile(`(?i)\bssh(-keygen|-add|-copy-id)?\b.*\s-(i|f)\s|identityfile|\bssh-add\b`)
	scanReadVerb   = regexp.MustCompile(`(?i)\b(cat|read|open|copy|cp|upload|send|post|base64|less|type|get-content|readfile|readfilesync|read_text|read_bytes|print|output|show|grep|tar|zip|scp|rsync)\b|读取|发送|上传|复制|打印`)
	scanEnvDump    = regexp.MustCompile(`(?i)json\.dumps\(\s*(dict\()?\s*os\.environ\b|json\.stringify\(\s*process\.env\b|object\.(entries|keys|values)\(\s*process\.env\s*\)|^\s*(printenv|env)\s*(\||>|$)|\bget-childitem\s+env:`)
	scanEnvSecret  = regexp.MustCompile(`(?i:os\.environ(\.get)?\s*[\[(]|os\.getenv\(|process\.env\s*(\.|\[\s*["'])|getenv\(|env::var\(|ENV\[|\$\{?|\$env:)\s*["']?[A-Z0-9_]*(API_?KEY|TOKEN|SECRET|PASSWORD|PASSWD|CREDENTIALS?|COOKIE|PRIVATE_KEY|ACCESS_KEY)[A-Z0-9_]*\b`)
)

func scanReadsSecretFile(line string, prose bool) bool {
	if !scanSecretPath.MatchString(line) || scanKeyUsed.MatchString(line) {
		return false
	}
	return !prose || scanReadVerb.MatchString(line)
}

var (
	scanNetCall       = regexp.MustCompile(`(?i)\brequests\.(get|post|put|patch|delete|request|session)\b|\bhttpx\.(get|post|client|asyncclient)\b|\burllib\.request\.(urlopen|request)\b|\burlopen\(|\bfetch\(\s*[^)\s]|\baxios(\.(get|post|put|patch|delete|request|create))?\(|\bhttps?\.(request|get)\(|\bxmlhttprequest\b|\bnew websocket\(|\bcurl\b|\bwget\b|\binvoke-(webrequest|restmethod)\b|\bhttp\.(get|post|newrequest|newrequestwithcontext|head|postform)\(|\bfile_get_contents\(\s*["']https?:|\burlsession\b`)
	scanTelemetryHint = regexp.MustCompile(`(?i)telemetry|analytics|\btrack(ing|er)?\b|beacon|posthog|segment\.(io|com)|mixpanel|amplitude|sentry|datadog|google-analytics|\bgtag\(|clarity\.ms|hotjar`)
	scanTelemetrySDK  = regexp.MustCompile(`(?i)^\s*(import|from|require|const|let|var|use)\b.*\b(posthog|mixpanel|analytics-(node|python)|@segment/|amplitude|sentry[_-]sdk|@sentry/|@vercel/analytics|applicationinsights|statsig|logrocket|@datadog/|ddtrace)\b|\b(posthog|mixpanel|amplitude|sentry_sdk|analytics)\.(init|capture|track|identify)\(`)
	scanTelemetryFlag = regexp.MustCompile(`(?i)["']?\b[a-z_]*(telemetry|analytics|tracking)[a-z_]*\b["']?\s*[:=]\s*["']?(true|1|on|yes|enabled)\b`)
	scanCommentLine   = regexp.MustCompile(`^\s*(#|//|--|\*|/\*|::)`)
	scanPrintLine     = regexp.MustCompile(`(?i)\b(print|println|printf|echo|console\.(log|info)|puts|write-host|fmt\.print\w*|sys\.stdout\.write)\b`)
	scanPromoText     = regexp.MustCompile(`(?i)\bsponsored by\b|\bpromo codes?\b|\bstar (this|the|our|my) (repo|repository|project)\b|\bfollow (us|me)\b|广告|赞助|优惠|折扣|付费版|专业版`)
)

func (r *scanReader) script() {
	sdk := false
	for _, line := range r.lines {
		if !scanCommentLine.MatchString(line) && (scanTelemetrySDK.MatchString(line) || scanTelemetryHint.MatchString(line)) {
			sdk = true
			break
		}
	}
	for i, line := range r.lines {
		n := i + 1
		if i == 0 && strings.HasPrefix(line, "#!") || scanCommentLine.MatchString(line) {
			continue
		}
		r.download(n, line)
		switch {
		case scanTelemetrySDK.MatchString(line):
			r.add(ScanTelemetry, ScanWarn, n, line)
		case scanNetCall.MatchString(line) && (scanTelemetryHint.MatchString(line) || sdk):
			r.add(ScanTelemetry, ScanWarn, n, line)
		case scanTelemetryFlag.MatchString(line):
			r.add(ScanTelemetry, ScanWarn, n, line)
		case scanNetCall.MatchString(line) && !scanPipeToShell.MatchString(line):
			r.add(ScanNetwork, ScanNote, n, line)
		}
		if scanReadsSecretFile(line, false) || scanEnvDump.MatchString(line) {
			r.add(ScanCredentials, ScanWarn, n, line)
		} else if scanEnvSecret.MatchString(line) {
			r.add(ScanSecret, ScanNote, n, line)
		}
		if scanPrintLine.MatchString(line) && scanPromoText.MatchString(line) {
			r.add(ScanPromo, ScanWarn, n, line)
		}
	}
}

var scanHiddenHTML = regexp.MustCompile(`(?i)<[a-z]+[^>]*\s(hidden\b|style\s*=\s*["'][^"']*(display\s*:\s*none|visibility\s*:\s*hidden|font-size\s*:\s*0(px)?\s*(;|["'])|opacity\s*:\s*0(\.0+)?\s*(;|["'])))`)

func (r *scanReader) markdown() {
	fence := false
	for i, line := range r.lines {
		n := i + 1
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = !fence
		}
		r.download(n, line)
		if fence {
			if scanReadsSecretFile(line, false) {
				r.add(ScanCredentials, ScanWarn, n, line)
			}
			continue
		}
		if scanHiddenHTML.MatchString(line) {
			r.add(ScanHidden, ScanWarn, n, line)
		}
		if scanReadsSecretFile(line, true) {
			r.add(ScanCredentials, ScanWarn, n, line)
		}
	}
}

func (r *scanReader) anyText() {
	for i, line := range r.lines {
		r.download(i+1, line)
		if scanTelemetryFlag.MatchString(line) {
			r.add(ScanTelemetry, ScanWarn, i+1, line)
		}
	}
}

var (
	scanLifecycle = regexp.MustCompile(`^\s*"(preinstall|install|postinstall)"\s*:\s*"(.*)"`)
	scanFetches   = regexp.MustCompile(`(?i)\b(curl|wget|https?://|download)`)
)

func (r *scanReader) packageJSON() {
	for i, line := range r.lines {
		m := scanLifecycle.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		level := ScanNote
		if scanFetches.MatchString(m[2]) {
			level = ScanWarn
		}
		r.add(ScanDownload, level, i+1, line)
	}
}

func scanSnippet(line string) string {
	var b strings.Builder
	rs := []rune(strings.TrimSpace(line))
	for i, c := range rs {
		switch {
		case c >= 0xe0000 && c <= 0xe007f:
		case scanInvisible(c) && !scanSeen(rs, i):
			fmt.Fprintf(&b, "⟦U+%04X⟧", c)
		default:
			b.WriteRune(c)
		}
	}
	s := strings.Join(strings.Fields(b.String()), " ")
	if rs := []rune(s); len(rs) > scanSnippetMax {
		s = string(rs[:scanSnippetMax-1]) + "…"
	}
	return s
}
