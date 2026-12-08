// Package selfupdate finds, verifies and stages vilox runtime releases.
//
// The feed is only a courier: a release is trusted because its SHA256SUMS is
// signed by the release key built into this binary, never because the feed
// says so. A verified payload downloads into a staging directory inside the
// runtime registry and is published by runtimecontrol, which owns the
// active.json flip; this package never touches the running Engine.
package selfupdate

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// FeedURL is where the newest release is described. VILOX_UPDATE_FEED points
// it elsewhere, for testing an update against a local server. The override
// changes only the courier: a release binary still requires the embedded
// release signature.
func FeedURL() string {
	if feed := os.Getenv("VILOX_UPDATE_FEED"); feed != "" {
		return feed
	}
	return defaultFeed
}

// defaultFeed is the stable name of the descriptor attached to the latest
// published GitHub release. Keeping the descriptor as a release asset preserves
// the existing single-object feed shape and avoids the API's unauthenticated
// rate limit; /releases/latest ignores drafts and pre-releases.
const defaultFeed = "https://github.com/vilox-io/vilox/releases/latest/download/update.json"

// Release is one published runtime version. The single asset is the complete
// payload archive (vilox and vilox-ios-webinspector ship in it together).
type Release struct {
	Version string `json:"version"`
	Notes   string `json:"notes,omitempty"`
	Asset   Asset  `json:"asset"`
	// Signed is what vouches for Asset's hash (signed.go).
	Signed *Signed `json:"signed,omitempty"`
}

// Asset is the release's payload archive.
type Asset struct {
	URL    string `json:"url"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// client bounds the feed's small answers; the payload archive downloads
// through fileClient, which has no total timeout — a slow download still
// moving goes on, and one that stops sending is ended by the stall timer.
var client = &http.Client{Timeout: 2 * time.Minute, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}

func fileClient() *http.Client {
	c := *client
	c.Timeout = 0
	return &c
}

// Latest asks the feed for the newest release and verifies it before any
// byte of it is trusted: semver shape first, signature at decode time.
func Latest(ctx context.Context) (*Release, error) {
	feed := FeedURL()
	if feed == "" {
		return nil, errors.New("UPDATE_FEED_UNCONFIGURED")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feed, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("UPDATE_FEED_UNREACHABLE: %v", redact(err))
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("UPDATE_FEED_REJECTED: %s", response.Status)
	}
	var release Release
	decoder := json.NewDecoder(io.LimitReader(response.Body, 1<<20))
	if err := decoder.Decode(&release); err != nil {
		return nil, fmt.Errorf("UPDATE_FEED_INVALID: %v", err)
	}
	if parse(release.Version) == nil {
		return nil, errors.New("UPDATE_FEED_VERSION_INVALID")
	}
	if release.Asset.URL == "" {
		return nil, errors.New("UPDATE_FEED_ASSET_MISSING")
	}
	if err := release.verify(); err != nil {
		return nil, err
	}
	return &release, nil
}

// redact strips the query of a transport error's address: a signed asset URL
// carries tokens that say nothing in a log line.
func redact(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		urlErr.URL = "<url>"
	}
	return err
}

// Newer reports whether version a comes after b. A pre-release comes before
// the release it leads up to.
func Newer(a, b string) bool {
	x, y := parse(a), parse(b)
	if x == nil || y == nil {
		return false
	}
	for i := range 3 {
		if x.n[i] != y.n[i] {
			return x.n[i] > y.n[i]
		}
	}
	return comparePre(x.pre, y.pre) > 0
}

// comparePre orders two pre-releases the way semver does (§11): no
// pre-release comes after any; otherwise identifier by identifier, numbers
// as numbers, a number before a word, and a shorter list before a longer one
// it starts.
func comparePre(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(x) && i < len(y); i++ {
		m, errM := strconv.ParseUint(x[i], 10, 64)
		n, errN := strconv.ParseUint(y[i], 10, 64)
		switch {
		case errM == nil && errN == nil:
			if m != n {
				return cmp.Compare(m, n)
			}
		case errM == nil:
			return -1
		case errN == nil:
			return 1
		default:
			if c := strings.Compare(x[i], y[i]); c != 0 {
				return c
			}
		}
	}
	return cmp.Compare(len(x), len(y))
}

type semver struct {
	n   [3]int
	pre string
}

func parse(v string) *semver {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	// build metadata ("+sha.5d0c1dc") plays no part in the order
	v, _, _ = strings.Cut(v, "+")
	v, pre, _ := strings.Cut(v, "-")
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return nil
	}
	var s semver
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil
		}
		s.n[i] = n
	}
	s.pre = pre
	return &s
}
