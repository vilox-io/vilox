package webview

import (
	"context"
	"encoding/base64"
	"errors"
	"sort"
	"strings"
	"sync"
)

type BrowserMember struct {
	Key     string
	Browser Browser
}
type browserSet struct {
	members  []BrowserMember
	mu       sync.Mutex
	closed   bool
	closeErr error
}

func NewBrowserSet(members []BrowserMember) (Browser, error) {
	if len(members) == 0 || len(members) > 16 {
		return nil, errors.New("WEBVIEW_NO_APP_OWNED_DEBUG_TARGET")
	}
	members = append([]BrowserMember(nil), members...)
	sort.Slice(members, func(i, j int) bool { return members[i].Key < members[j].Key })
	for i, v := range members {
		if v.Key == "" || v.Browser == nil || i > 0 && members[i-1].Key == v.Key {
			return nil, errors.New("WEBVIEW_BROWSER_SET_INVALID")
		}
	}
	return &browserSet{members: members}, nil
}
func (b *browserSet) Targets(ctx context.Context) (Inventory, error) {
	out := []Target{}
	inventories := make([]Inventory, 0, len(b.members))
	app := ""
	for _, member := range b.members {
		inventory, err := member.Browser.Targets(ctx)
		if err != nil {
			return Inventory{}, err
		}
		inventories = append(inventories, inventory)
		for _, target := range inventory.Targets {
			if target.App == "" || app != "" && target.App != app {
				return Inventory{}, errors.New("WEBVIEW_CROSS_APP_TARGET_REJECTED")
			}
			app = target.App
			target.TargetID = base64.RawURLEncoding.EncodeToString([]byte(member.Key)) + "/" + target.TargetID
			out = append(out, target)
		}
	}
	return Inventory{Targets: out, browser: b, attach: func(ctx context.Context, id string) (Page, error) {
		return b.attach(ctx, inventories, id)
	}}, nil
}
func (b *browserSet) Attach(ctx context.Context, inventory Inventory, id string) (Page, error) {
	return inventory.attachPage(ctx, b, id)
}
func (b *browserSet) attach(ctx context.Context, inventories []Inventory, id string) (Page, error) {
	parts := strings.SplitN(id, "/", 2)
	if len(parts) != 2 {
		return nil, errors.New("WEBVIEW_TARGET_INVALID")
	}
	key, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	for i, member := range b.members {
		if member.Key == string(key) {
			return member.Browser.Attach(ctx, inventories[i], parts[1])
		}
	}
	return nil, errors.New("WEBVIEW_TARGET_NOT_OWNED")
}
func (b *browserSet) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return b.closeErr
	}
	b.closed = true
	var failures []error
	for _, member := range b.members {
		if err := member.Browser.Close(); err != nil {
			failures = append(failures, err)
		}
	}
	b.closeErr = errors.Join(failures...)
	return b.closeErr
}
