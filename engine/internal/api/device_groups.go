package api

import (
	"context"
	"errors"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

const deviceGroupKind = "device_group"

func validDeviceGroupName(name string) bool {
	return name != "" && name == strings.TrimSpace(name)
}

func validDeviceGroupIDs(ids []string) bool {
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || id != strings.TrimSpace(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (s *Server) listDeviceGroups(ctx context.Context) ([]contracts.DeviceGroup, error) {
	rows, err := s.Store.List(ctx, deviceGroupKind, "")
	if err != nil {
		return nil, err
	}
	groups := make([]contracts.DeviceGroup, 0, len(rows))
	for _, raw := range rows {
		var group contracts.DeviceGroup
		if err = contracts.DecodeJSON(raw, &group); err != nil {
			return nil, err
		}
		groups = append(groups, group)
	}
	return groups, nil
}

// deviceGroups stores operator grouping preferences only. Membership is not
// resolved against live device discovery, so a group never creates or retains
// an offline device in the device list.
func (s *Server) deviceGroups(ctx context.Context, r contracts.APIRequest) (any, error) {
	action := str(r.Params, "action")
	switch action {
	case "list":
		groups, err := s.listDeviceGroups(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"groups": groups}, nil
	case "save", "remove":
	default:
		return nil, errors.New("DEVICE_GROUP_ACTION_INVALID")
	}
	name := str(r.Params, "name")
	if !validDeviceGroupName(name) {
		return nil, errors.New("DEVICE_GROUP_NAME_INVALID")
	}
	if action == "remove" {
		if err := s.Store.Delete(ctx, deviceGroupKind, name); err != nil {
			return nil, err
		}
	} else {
		ids, decodeErr := decodeParams[[]string](r.Params["deviceIds"])
		if decodeErr != nil || len(ids) == 0 || !validDeviceGroupIDs(ids) {
			return nil, errors.New("DEVICE_GROUP_DEVICES_INVALID")
		}
		if err := s.Store.Put(ctx, deviceGroupKind, name, "", contracts.DeviceGroup{Name: name, DeviceIDs: ids}); err != nil {
			return nil, err
		}
	}
	groups, err := s.listDeviceGroups(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"groups": groups}, nil
}
