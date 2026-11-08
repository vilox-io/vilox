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
	members = append([]BrowserMember(nil), members...)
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
		owners = append(owners, owner)
	}
	return b.owner(owners)
}

func (b *browserSet) owner(owners []Owner) (Owner, error) {
	bound := make([]struct {
		Key   string
		Owner Owner
	}, len(owners))
	for i, owner := range owners {
		if owner.App == "" || owner.ProcessID == "" || owner.ProcessStart == "" || owner.Proof == "" {
			return Owner{}, errors.New("WEBVIEW_APP_OWNER_UNCONFIRMED")
		}
		if owner.App != owners[0].App {
			return Owner{}, errors.New("WEBVIEW_CROSS_APP_TARGET_REJECTED")
		}
		bound[i].Key, bound[i].Owner = b.members[i].Key, owner
	}
	return Owner{App: owners[0].App, ProcessID: owners[0].ProcessID, ProcessStart: owners[0].ProcessStart, Proof: Proof(bound)}, nil
}

func (b *browserSet) Targets(ctx context.Context) (Inventory, error) {
	out := []Target{}
	owners := make([]Owner, 0, len(b.members))
	inventories := make([]Inventory, 0, len(b.members))
	for _, member := range b.members {
		inventory, err := member.Browser.Targets(ctx)
		if err != nil {
			return Inventory{}, err
		}
		owners = append(owners, inventory.Owner)
		inventories = append(inventories, inventory)
		for _, target := range inventory.Targets {
			if target.App != inventory.Owner.App {
				return Inventory{}, errors.New("WEBVIEW_CROSS_APP_TARGET_REJECTED")
			}
			target.TargetID = base64.RawURLEncoding.EncodeToString([]byte(member.Key)) + "/" + target.TargetID
			out = append(out, target)
		}
	}
	owner, err := b.owner(owners)
	if err != nil {
		return Inventory{}, err
	}
	// One member's inventory already checks its owner before and after the
	// remote read. Multiple members need a final pass because an earlier
	// process can change while a later member is queried.
	if len(b.members) > 1 {
		after, err := b.Verify(ctx)
		if err != nil {
			return Inventory{}, err
		}
		if after != owner {
			return Inventory{}, errors.New("WEBVIEW_APP_OWNER_CHANGED")
		}
	}
	return Inventory{Owner: owner, Targets: out, browser: b, attach: func(ctx context.Context, id string) (Page, error) {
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
	var failures []error
	for _, member := range b.members {
		if err := member.Browser.Close(); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
