package publish

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

const TokenKey = "GITLAB_TOKEN"

var ErrCredentialMissing = errors.New("PUBLISH_CREDENTIAL_MISSING")

type WorkspaceEnvironment interface {
	Entry(context.Context, string, string) (contracts.EnvVarEntry, error)
}

func httpsPort(u *url.URL) int {
	if u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") ||
		u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return 0
	}
	if u.Port() == "" {
		return 443
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		return 0
	}
	return int(port)
}

func parseOrigin(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	return u, err == nil && httpsPort(u) != 0 && (u.Path == "" || u.Path == "/") && !strings.Contains(raw, "#")
}

func ValidOrigin(raw string) bool {
	_, ok := parseOrigin(raw)
	return ok
}

func ResolveCredential(ctx context.Context, workspaceID string, resolver WorkspaceEnvironment) (Credential, error) {
	if workspaceID != "" && resolver != nil {
		entry, err := resolver.Entry(ctx, workspaceID, TokenKey)
		if err != nil {
			return Credential{}, err
		}
		if token := strings.TrimSpace(entry.Value); token != "" {
			return Credential{Token: token, Origin: entry.PublishOrigin, Source: CredentialWorkspace}, nil
		}
	}
	if token := strings.TrimSpace(os.Getenv(TokenKey)); token != "" {
		return Credential{Token: token, Origin: os.Getenv("GITLAB_PUBLISH_ORIGIN"), Source: CredentialEnvironment}, nil
	}
	return Credential{}, ErrCredentialMissing
}
