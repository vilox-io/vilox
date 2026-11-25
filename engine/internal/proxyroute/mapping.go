package proxyroute

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"strconv"
	"strings"
)

type Mapping struct {
	Target, First, Second, Direction string
}

func TCPPort(address string) (string, error) {
	_, port, err := net.SplitHostPort(address)
	number, parseErr := strconv.Atoi(port)
	if err != nil || parseErr != nil || number < 1 || number > 65535 || strconv.Itoa(number) != port {
		return "", errors.New("PROXY_ROUTE_PORT_INVALID")
	}
	return "tcp:" + port, nil
}

func validTCP(value string) bool {
	port, ok := strings.CutPrefix(value, "tcp:")
	number, err := strconv.Atoi(port)
	return ok && err == nil && number > 0 && number <= 65535 && strconv.Itoa(number) == port
}

func validEndpoint(value string) bool {
	if strings.HasPrefix(value, "tcp:") {
		return validTCP(value)
	}
	for _, prefix := range []string{"localabstract:", "localreserved:", "localfilesystem:", "dev:", "jdwp:", "ark:"} {
		if strings.HasPrefix(value, prefix) && len(value) > len(prefix) {
			return true
		}
	}
	return false
}

// ADB's selected reverse inventory has a transport label in column one (it
// may be UsbFfs, not the hardware serial). Hardware/boot proof belongs to the
// pinned transport; the mapping still requires exact two-port comparison.
func ADBReverseInventory(raw []byte) ([]Mapping, error) {
	result := []Mapping{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[0] == "" || !validEndpoint(fields[1]) || !validEndpoint(fields[2]) {
			return nil, errors.New("ADB_PROXY_REVERSE_INVENTORY_INVALID")
		}
		result = append(result, Mapping{Target: fields[0], First: fields[1], Second: fields[2], Direction: "reverse"})
	}
	return result, nil
}

func HDCInventory(raw []byte) ([]Mapping, error) {
	result := []Mapping{}
	text := strings.TrimSpace(string(raw))
	if text == "[Empty]" {
		return result, nil
	}
	if text == "" {
		return nil, errors.New("HDC_PROXY_ROUTE_INVENTORY_UNCONFIRMED")
	}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 4 || fields[0] == "" || fields[3] != "[Forward]" && fields[3] != "[Reverse]" {
			return nil, errors.New("HDC_PROXY_ROUTE_INVENTORY_INVALID")
		}
		if !validEndpoint(fields[1]) || !validEndpoint(fields[2]) {
			return nil, errors.New("HDC_PROXY_ROUTE_INVENTORY_INVALID")
		}
		direction := "forward"
		if fields[3] == "[Reverse]" {
			direction = "reverse"
		}
		result = append(result, Mapping{Target: fields[0], First: fields[1], Second: fields[2], Direction: direction})
	}
	return result, nil
}

func ReverseMatch(mappings []Mapping, target, device, host string) (bool, error) {
	found := false
	for _, mapping := range mappings {
		if mapping.Direction != "reverse" || mapping.First != device || target != "" && mapping.Target != target {
			continue
		}
		if mapping.Second != host || found {
			return false, errors.New("PROXY_REVERSE_OWNER_CHANGED")
		}
		found = true
	}
	return found, nil
}

// HDC deletes by endpoint strings in its server-wide task table. A matching
// tuple must designate only this target and reverse direction.
func HDCUnambiguous(mappings []Mapping, target, device, host string) error {
	for _, mapping := range mappings {
		if mapping.First != device || mapping.Second != host {
			continue
		}
		if mapping.Target != target {
			return errors.New("HDC_PROXY_REVERSE_TARGET_AMBIGUOUS")
		}
		if mapping.Direction != "reverse" {
			return errors.New("HDC_PROXY_REVERSE_DIRECTION_AMBIGUOUS")
		}
	}
	return nil
}

func Proof(kind string, route Route) string {
	hash := sha256.Sum256([]byte(route.RouteID + "\x00" + route.PlatformIdentityRef + "\x00" + route.DebugTarget + "\x00" + route.BootIdentity + "\x00" + route.HostAddress + "\x00" + route.ProxyAddress))
	return kind + ":" + hex.EncodeToString(hash[:])
}

func DirectPlan() map[string]string { return map[string]string{"direction": "direct"} }
