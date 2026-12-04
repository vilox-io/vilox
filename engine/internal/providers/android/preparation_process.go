package android

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

func (p *Provider) currentUser(ctx context.Context, transport *lifecycleTransport) (string, error) {
	out, err := transport.shell(ctx, []string{"am", "get-current-user"})
	if err != nil {
		return "", err
	}
	user := strings.TrimSpace(string(out))
	n, parseErr := strconv.ParseUint(user, 10, 32)
	if parseErr != nil || strconv.FormatUint(n, 10) != user {
		return "", errors.New("invalid Android current user")
	}
	return user, nil
}
