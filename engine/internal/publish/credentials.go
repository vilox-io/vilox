package publish

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/envvars"
	corestore "github.com/vilox-io/vilox/engine/internal/store"
)

var ErrCredentialMissing = errors.New("PUBLISH_CREDENTIAL_MISSING")

type WorkspaceEnvironment interface {
	Resolve(context.Context, string) (map[string]string, error)
}

type envvarResolver struct {
	service *envvars.Service
}

func (r envvarResolver) Resolve(ctx context.Context, workspaceID string) (map[string]string, error) {
	return r.service.Resolve(ctx, workspaceID)
}

func ResolveCredential(ctx context.Context, workspaceID string, resolver WorkspaceEnvironment) (Credential, error) {
	if workspaceID != "" && resolver != nil {
		values, err := resolver.Resolve(ctx, workspaceID)
		if err != nil {
			return Credential{}, err
		}
		if token := strings.TrimSpace(values["GITLAB_TOKEN"]); token != "" {
			return Credential{Token: token, Source: CredentialWorkspace}, nil
		}
	}
	if token := strings.TrimSpace(os.Getenv("GITLAB_TOKEN")); token != "" {
		return Credential{Token: token, Source: CredentialEnvironment}, nil
	}
	return Credential{}, ErrCredentialMissing
}

func NewWorkspaceEnvironment(store *corestore.Store) WorkspaceEnvironment {
	return envvarResolver{service: &envvars.Service{Store: store}}
}
