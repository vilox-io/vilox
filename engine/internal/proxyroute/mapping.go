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

func HDCInventory(raw []byte, selectedTarget string) ([]Mapping, error) {
	result := []Mapping{}
	if selectedTarget == "" {
		return nil, errors.New("HDC_PROXY_ROUTE_TARGET_UNCONFIRMED")
	}
	text := strings.TrimSpace(string(raw))
	if text == "[Empty]" {
		return result, nil
	}
	if text == "" {
		return nil, errors.New("HDC_PROXY_ROUTE_INVENTORY_UNCONFIRMED")
	}
	lines := []string{}
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "FreeChannelContinue handle->data is nullptr") {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) == 1 && strings.HasPrefix(strings.TrimSpace(lines[0]), "[Empty]") {
		return result, nil
	}
	for _, line := range lines {
		fields := strings.Fields(line)
		var target, first, second, direction string
		switch {
		case len(fields) == 4 && fields[3] != "":
			target, first, second, direction = fields[0], fields[1], fields[2], fields[3]
		case len(fields) == 3 && strings.HasPrefix(fields[0], "'") && strings.HasSuffix(fields[1], "'"):
			target = selectedTarget
			first = strings.TrimPrefix(fields[0], "'")
			second = strings.TrimSuffix(fields[1], "'")
			direction = fields[2]
		default:
			return nil, errors.New("HDC_PROXY_ROUTE_INVENTORY_INVALID")
		}
		if direction != "[Forward]" && direction != "[Reverse]" {
			return nil, errors.New("HDC_PROXY_ROUTE_INVENTORY_INVALID")
		}
		if !validEndpoint(first) || !validEndpoint(second) {
			return nil, errors.New("HDC_PROXY_ROUTE_INVENTORY_INVALID")
		}
		mappingDirection := "forward"
		if direction == "[Reverse]" {
			mappingDirection = "reverse"
		}
		result = append(result, Mapping{Target: target, First: first, Second: second, Direction: mappingDirection})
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
		if mapping.Target != "" && mapping.Target != target {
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
