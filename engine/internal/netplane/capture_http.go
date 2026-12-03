package netplane

import (
	"bufio"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"golang.org/x/net/http/httpguts"
)

const maxCapturedBody = contracts.MaxCapturedBodyBytes

type requestMatch struct {
	request  *http.Request
	query    url.Values
	patterns map[string]*regexp.Regexp
}

func ruleMatch(rule Rule, match *requestMatch) (bool, int) {
	r := match.request
	host := r.URL.Hostname()
	if host == "" {
		host = r.Host
	}
	if rule.Method != "" && !strings.EqualFold(rule.Method, r.Method) {
		return false, 0
	}
	if rule.URL != "" && rule.URL != r.URL.String() {
		return false, 0
	}
	if rule.Host != "" && !strings.EqualFold(rule.Host, host) {
		return false, 0
	}
	if rule.Path != "" && rule.Path != r.URL.Path {
		return false, 0
	}
	if rule.PathRegex != "" && !match.patterns[rule.PathRegex].MatchString(r.URL.Path) {
		return false, 0
	}
	for key, expected := range rule.RequestHeaders {
		if len(r.Header.Values(key)) == 0 || r.Header.Get(key) != expected {
			return false, 0
		}
	}
	if len(rule.Query) > 0 && match.query == nil {
		match.query = r.URL.Query()
	}
	for key, expected := range rule.Query {
		if _, present := match.query[key]; !present || match.query.Get(key) != expected {
			return false, 0
		}
	}
	score := 0
	if rule.Method != "" {
		score += 4
	}
	if rule.URL != "" {
		score += 12
	}
	if rule.Host != "" {
		score += 4
	}
	if rule.Path != "" {
		score += 4
	}
	if rule.PathRegex != "" {
		score += 2
	}
	score += len(rule.RequestHeaders) * 2
	score += len(rule.Query) * 2
	return true, score
}

func selectRule(rules []Rule, match *requestMatch) *Rule {
	var selected *Rule
	best := -1
	for index := range rules {
		matched, score := ruleMatch(rules[index], match)
		if matched && score > best {
			selected = &rules[index]
			best = score
		}
	}
	return selected
}

func headerMap(header http.Header) map[string]string {
	result := map[string]string{}
	for name, values := range header {
		result[name] = strings.Join(values, ", ")
	}
	return result
}

func removeHop(header http.Header) {
	for _, value := range header.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			header.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range []string{"Connection", "Proxy-Connection", "Proxy-Authorization", "Proxy-Authenticate", "Keep-Alive", "TE", "Trailer", "Transfer-Encoding", "Upgrade"} {
		header.Del(name)
	}
}

func removeRequestHop(outgoing, incoming http.Header) {
	removeHop(outgoing)
	if httpguts.HeaderValuesContainsToken(incoming.Values("Te"), "trailers") {
		outgoing.Set("Te", "trailers")
	}
}

func grpcMediaType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && strings.HasPrefix(strings.ToLower(mediaType), "application/grpc")
}

func jsonMediaType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && (mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"))
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(body []byte) (int, error) { return c.reader.Read(body) }

type oneListener struct {
	conn net.Conn
	done chan struct{}
	once sync.Once
}

func (l *oneListener) Accept() (net.Conn, error) {
	var conn net.Conn
	l.once.Do(func() { conn = l.conn })
	if conn != nil {
		return &notifyConn{Conn: conn, done: l.done}, nil
	}
	<-l.done
	return nil, net.ErrClosed
}

func (l *oneListener) Close() error {
	err := l.conn.Close()
	select {
	case <-l.done:
	default:
		close(l.done)
	}
	return err
}

func (l *oneListener) Addr() net.Addr { return l.conn.LocalAddr() }

type notifyConn struct {
	net.Conn
	done chan struct{}
	once sync.Once
}

func (c *notifyConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		select {
		case <-c.done:
		default:
			close(c.done)
		}
	})
	return err
}
