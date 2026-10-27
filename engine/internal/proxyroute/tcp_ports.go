package proxyroute

import (
	"errors"
	"strconv"
	"strings"
)

// TCPPorts reads the concatenated Linux IPv4 and IPv6 socket tables. Every
// local port counts, including outbound connections and closing sockets: they
// can prevent a wildcard reverse listener from binding too.
func TCPPorts(raw []byte) (map[int]bool, error) {
	invalid := errors.New("PROXY_TCP_PORT_INVENTORY_INVALID")
	if !strings.HasSuffix(string(raw), "\n") {
		return nil, invalid
	}
	ports := map[int]bool{}
	tables := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[0] == "sl" && fields[1] == "local_address" && (fields[2] == "rem_address" || fields[2] == "remote_address") && fields[3] == "st" {
			tables++
			if tables > 2 {
				return nil, invalid
			}
			continue
		}
		if tables == 0 || len(fields) < 4 {
			return nil, invalid
		}
		address, port, ok := strings.Cut(fields[1], ":")
		addressLength := 8
		if tables == 2 {
			addressLength = 32
		}
		if !ok || len(address) != addressLength || len(port) != 4 {
			return nil, invalid
		}
		for _, digit := range address {
			if !strings.ContainsRune("0123456789abcdefABCDEF", digit) {
				return nil, invalid
			}
		}
		n, err := strconv.ParseUint(port, 16, 16)
		if err != nil {
			return nil, invalid
		}
		if n != 0 {
			ports[int(n)] = true
		}
	}
	if tables != 2 {
		return nil, invalid
	}
	return ports, nil
}
