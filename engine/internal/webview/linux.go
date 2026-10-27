package webview

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type LinuxProcess struct{ PID, UID, Name string }

var appIdentifier = regexp.MustCompile(`^[A-Za-z0-9_]+(?:\.[A-Za-z0-9_]+)+$`)
var processNumber = regexp.MustCompile(`^[0-9]+$`)
var processRow = regexp.MustCompile(`^([0-9]+)\s+(\S+)\s+(.+)$`)

func ValidApp(app string) bool { return appIdentifier.MatchString(app) }
func ProcessTable(raw []byte, app string) ([]LinuxProcess, error) {
	if !ValidApp(app) {
		return nil, errors.New("WEBVIEW_APP_ID_INVALID")
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) < 2 || strings.Join(strings.Fields(lines[0]), " ") != "PID UID NAME" {
		return nil, errors.New("WEBVIEW_PROCESS_INVENTORY_INVALID")
	}
	all := []LinuxProcess{}
	main := []LinuxProcess{}
	seen := map[string]bool{}
	for _, line := range lines[1:] {
		// NAME is the final text column: Linux kernel thread names can contain
		// spaces. Splitting the whole row into words rejects valid inventories.
		fields := processRow.FindStringSubmatch(strings.TrimSpace(line))
		if fields == nil || seen[fields[1]] {
			return nil, errors.New("WEBVIEW_PROCESS_INVENTORY_INVALID")
		}
		seen[fields[1]] = true
		p := LinuxProcess{fields[1], fields[2], fields[3]}
		all = append(all, p)
		if p.Name == app {
			main = append(main, p)
		}
	}
	if len(main) != 1 {
		return nil, errors.New("WEBVIEW_APP_PROCESS_MISSING_OR_AMBIGUOUS")
	}
	result := []LinuxProcess{}
	for _, p := range all {
		if p.UID == main[0].UID && (p.Name == app || strings.HasPrefix(p.Name, app+":")) {
			result = append(result, p)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].PID < result[j].PID })
	return result, nil
}
func ProcessStart(raw []byte, pid string) (string, error) {
	text := strings.TrimSpace(string(raw))
	end := strings.LastIndex(text, ") ")
	begin := strings.Index(text, " (")
	if end < begin || begin < 1 || text[:begin] != pid {
		return "", errors.New("WEBVIEW_PROCESS_START_UNCONFIRMED")
	}
	fields := strings.Fields(text[end+2:])
	if len(fields) < 20 || !processNumber.MatchString(fields[19]) || fields[19] == "0" {
		return "", errors.New("WEBVIEW_PROCESS_START_UNCONFIRMED")
	}
	return fields[19], nil
}
func ProcessUID(raw []byte) (string, error) {
	matches := regexp.MustCompile(`(?m)^Uid:\s+([0-9]+)\s+[0-9]+\s+[0-9]+\s+[0-9]+\s*$`).FindAllStringSubmatch(string(raw), -1)
	if len(matches) != 1 {
		return "", errors.New("WEBVIEW_PROCESS_UID_UNCONFIRMED")
	}
	return matches[0][1], nil
}
func Proof(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type UnixSocket struct{ Name, PID, Inode string }

func AndroidSockets(raw []byte, processes []LinuxProcess) ([]UnixSocket, error) {
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return nil, errors.New("WEBVIEW_UNIX_INVENTORY_INVALID")
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if strings.Join(strings.Fields(lines[0]), " ") != "Num RefCount Protocol Flags Type St Inode Path" {
		return nil, errors.New("WEBVIEW_UNIX_INVENTORY_INVALID")
	}
	hexField := func(text string, width int) (uint64, bool) {
		if len(text) != width {
			return 0, false
		}
		value, err := strconv.ParseUint(text, 16, width*4)
		return value, err == nil
	}
	pids := map[string]bool{}
	for _, p := range processes {
		pids[p.PID] = true
	}
	pattern := regexp.MustCompile(`^@webview_devtools_remote_([0-9]+)$`)
	seen := map[string]bool{}
	seenInodes := map[string]bool{}
	out := []UnixSocket{}
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) < 7 {
			return nil, errors.New("WEBVIEW_UNIX_INVENTORY_INVALID")
		}
		pointer, colon := strings.CutSuffix(fields[0], ":")
		_, pointerErr := strconv.ParseUint(pointer, 16, 64)
		_, refsOK := hexField(fields[1], 8)
		protocol, protocolOK := hexField(fields[2], 8)
		flags, flagsOK := hexField(fields[3], 8)
		kind, kindOK := hexField(fields[4], 4)
		state, stateOK := hexField(fields[5], 2)
		inode, inodeErr := strconv.ParseUint(fields[6], 10, 64)
		if !colon || pointerErr != nil || !refsOK || !protocolOK || protocol != 0 ||
			!flagsOK || flags != 0 && flags != 0x10000 || !kindOK || !stateOK || state < 1 || state > 4 ||
			!processNumber.MatchString(fields[6]) || inodeErr != nil || strconv.FormatUint(inode, 10) != fields[6] {
			return nil, errors.New("WEBVIEW_UNIX_INVENTORY_INVALID")
		}
		// Linux unix_seq_show emits __SO_ACCEPTCON only for TCP_LISTEN,
		// SOCK_STREAM is 1 and a socket-backed listener is SS_UNCONNECTED (1).
		// Accepted connections retain the server's path with a different inode;
		// their zero Flags must never be counted as another listening endpoint.
		// https://github.com/torvalds/linux/blob/v6.6/net/unix/af_unix.c
		if flags != 0x10000 || kind != 1 || state != 1 {
			continue
		}
		if len(fields) != 8 {
			continue
		}
		match := pattern.FindStringSubmatch(fields[7])
		if len(match) != 2 || !pids[match[1]] {
			continue
		}
		if seen[fields[7]] || seenInodes[fields[6]] || inode == 0 {
			return nil, errors.New("WEBVIEW_UNIX_SOCKET_AMBIGUOUS")
		}
		seen[fields[7]] = true
		seenInodes[fields[6]] = true
		out = append(out, UnixSocket{strings.TrimPrefix(fields[7], "@"), match[1], fields[6]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
func OwnsSocket(raw []byte, inode string) bool {
	if !processNumber.MatchString(inode) || inode == "0" {
		return false
	}
	want := "socket:[" + inode + "]"
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 2 && fields[len(fields)-2] == "->" && fields[len(fields)-1] == want {
			return true
		}
	}
	return false
}

// The caller binds the kernel UID to an exact OS bundle identity and process
// generation. This check only validates the listener inventory, not that App
// mapping; socket labels and process-name substrings are never ownership proof.
func TCPListener(raw []byte, port int, uid string) (string, error) {
	if port < 1025 || port > 65535 || !processNumber.MatchString(uid) {
		return "", errors.New("WEBVIEW_TCP_BINDING_REQUIRED")
	}
	found := []string{}
	headers := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.Contains(line, "local_address") {
			headers++
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 10 {
			return "", errors.New("WEBVIEW_TCP_INVENTORY_INVALID")
		}
		local := strings.Split(fields[1], ":")
		if len(local) != 2 {
			return "", errors.New("WEBVIEW_TCP_INVENTORY_INVALID")
		}
		p, err := strconv.ParseUint(local[1], 16, 16)
		if err != nil {
			return "", errors.New("WEBVIEW_TCP_INVENTORY_INVALID")
		}
		if p == uint64(port) && fields[3] == "0A" {
			if fields[7] != uid || !processNumber.MatchString(fields[9]) || fields[9] == "0" {
				return "", errors.New("WEBVIEW_TCP_OWNER_UNCONFIRMED")
			}
			found = append(found, fields[9])
		}
	}
	if headers == 0 || len(found) != 1 {
		return "", errors.New("WEBVIEW_TCP_OWNER_UNCONFIRMED")
	}
	return found[0], nil
}
