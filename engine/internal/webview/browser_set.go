package webview

import (
	"context"
	"encoding/base64"
	"errors"
	"sort"
	"strings"
)

type BrowserMember struct {
	Key     string
	Browser Browser
}
type browserSet struct{ members []BrowserMember }

func NewBrowserSet(members []BrowserMember) (Browser, error) {
	if len(members) == 0 || len(members) > 16 {
		return nil, errors.New("WEBVIEW_NO_APP_OWNED_DEBUG_TARGET")
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Key < members[j].Key })
	for i, v := range members {
		if v.Key == "" || v.Browser == nil || i > 0 && members[i-1].Key == v.Key {
			return nil, errors.New("WEBVIEW_BROWSER_SET_INVALID")
		}
	}
	return &browserSet{members: members}, nil
}
func (b *browserSet) Verify(ctx context.Context) (Owner, error) {
	owners := []Owner{}
	for _, member := range b.members {
		owner, err := member.Browser.Verify(ctx)
		if err != nil {
			return Owner{}, err
		}
		if len(owners) > 0 && owner.App != owners[0].App {
			return Owner{}, errors.New("WEBVIEW_CROSS_APP_TARGET_REJECTED")
		}
		owners = append(owners, owner)
	}
	return Owner{App: owners[0].App, ProcessID: owners[0].ProcessID, ProcessStart: owners[0].ProcessStart, Proof: Proof(owners)}, nil
}
func (b *browserSet) Targets(ctx context.Context) ([]Target, error) {
	out := []Target{}
	for _, member := range b.members {
		targets, err := member.Browser.Targets(ctx)
		if err != nil {
			return nil, err
		}
		for _, target := range targets {
			target.TargetID = base64.RawURLEncoding.EncodeToString([]byte(member.Key)) + "/" + target.TargetID
			out = append(out, target)
		}
	}
	return out, nil
}
func (b *browserSet) Attach(ctx context.Context, id string) (Page, error) {
	parts := strings.SplitN(id, "/", 2)
	if len(parts) != 2 {
		return nil, errors.New("WEBVIEW_TARGET_INVALID")
	}
	key, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	for _, member := range b.members {
		if member.Key == string(key) {
			return member.Browser.Attach(ctx, parts[1])
		}
	}
	return nil, errors.New("WEBVIEW_TARGET_NOT_OWNED")
}
func (b *browserSet) Close() error {
	var failures []error
	for _, member := range b.members {
		if err := member.Browser.Close(); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
