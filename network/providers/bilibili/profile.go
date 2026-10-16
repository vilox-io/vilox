// Package bilibili contains Bilibili protocol conventions for Vilox Network.
package bilibili

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	network "vilox.local/network"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type Profile struct{}

func New() Profile         { return Profile{} }
func (Profile) ID() string { return "bilibili" }

var headerTypes = map[string]string{
	"x-bili-locale-bin":       "bilibili.metadata.locale.Locale",
	"x-bili-metadata-bin":     "bilibili.metadata.Metadata",
	"x-bili-fawkes-req-bin":   "bilibili.metadata.fawkes.FawkesReq",
	"x-bili-fawkes-resp-bin":  "bilibili.metadata.fawkes.FawkesReply",
	"x-bili-restriction-bin":  "bilibili.metadata.restriction.Restriction",
	"x-bili-exps-bin":         "bilibili.metadata.parabox.Exps",
	"x-bili-device-bin":       "bilibili.metadata.device.Device",
	"x-bili-network-bin":      "bilibili.metadata.network.Network",
	"grpc-status-details-bin": "bilibili.rpc.Status",
}

func (Profile) MetadataTypes() map[string]string {
	result := make(map[string]string, len(headerTypes))
	for key, value := range headerTypes {
		result[key] = value
	}
	return result
}

var markerPattern = regexp.MustCompile(`^vilox-[a-zA-Z0-9-]{8,80}$`)

func (Profile) ValidateRule(rule network.Rule, _ *network.Registry) (bool, error) {
	for _, patch := range rule.Patches {
		switch patch.Op {
		case "assert_no_view_ad":
			if rule.Mode != "pb_patch" || rule.Protocol != "grpc" {
				return false, fmt.Errorf("View ad guard requires a PB patch rule")
			}
		case "assert_no_feed_ad", "inject_feed_item", "inject_story_item":
			if rule.Mode != "json_patch" || rule.Protocol != "json" {
				return false, fmt.Errorf("feed and Story operations require a JSON patch rule")
			}
		}
	}
	if rule.Mode != "event_ack" {
		return false, nil
	}
	validEndpoint := rule.Host == "cm.bilibili.com" && (rule.Path == "/cm/api/fees/wise" || rule.Path == "/cm/api/conversion/mobile/v2")
	if !validEndpoint || rule.Method != "POST" || rule.Protocol != "json" || !markerPattern.MatchString(rule.Marker) || len(rule.QueryFields) > 0 || len(rule.RequestFields) > 0 || len(rule.Headers) > 0 || len(rule.Trailers) > 0 || len(rule.Patches) > 0 || rule.SchemaHash != "" || rule.DelayMS != 0 || rule.GRPCStatus != 0 || (rule.Status != 0 && rule.Status != 200) || !network.JSONEqual(rule.Body, json.RawMessage(`{"code":0}`)) {
		return true, fmt.Errorf("event acknowledgement requires an exact Bilibili event endpoint, test marker and code 0")
	}
	return true, nil
}

func (Profile) MatchRule(rule network.Rule, request json.RawMessage) (bool, bool, error) {
	if rule.Mode != "event_ack" {
		return false, false, nil
	}
	root, err := decodeJSON(request)
	if err != nil {
		return true, false, err
	}
	object, ok := root.(map[string]any)
	if !ok {
		return true, false, fmt.Errorf("event request is not an object")
	}
	uploads, ok := object["uploads"].([]any)
	if !ok || len(uploads) == 0 {
		return true, false, fmt.Errorf("event uploads are unavailable")
	}
	for _, raw := range uploads {
		upload, ok := raw.(map[string]any)
		if !ok {
			return true, false, fmt.Errorf("event upload is not an object")
		}
		if upload["ad_cb"] != rule.Marker {
			return true, false, nil
		}
	}
	return true, true, nil
}

func (Profile) ValidatePatch(patch network.PBPatch) (bool, error) {
	switch patch.Op {
	case "assert_no_view_ad":
		if patch.Path != "/cm" || len(patch.Value) > 0 || patch.Selector != nil {
			return true, fmt.Errorf("View ad guard requires /cm and no value or selector")
		}
	case "assert_no_feed_ad":
		if !feedPath(patch.Path) || len(patch.Value) > 0 || patch.Selector != nil {
			return true, fmt.Errorf("Feed ad guard requires /data/items/index and no value or selector")
		}
	case "inject_feed_item", "inject_story_item":
		if !feedPath(patch.Path) || len(patch.Value) == 0 || patch.Selector != nil || !json.Valid(patch.Value) {
			return true, fmt.Errorf("feed or Story injection requires /data/items/index and an item value")
		}
	default:
		return false, nil
	}
	return true, nil
}

func feedPath(path string) bool {
	parts := strings.Split(path, "/")
	return len(parts) == 4 && parts[0] == "" && parts[1] == "data" && parts[2] == "items" && regexp.MustCompile(`^(0|[1-9][0-9]*)$`).MatchString(parts[3])
}

func decodeJSON(raw []byte) (any, error) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func valueAt(root any, path string) (any, error) {
	current := root
	for _, token := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		switch node := current.(type) {
		case map[string]any:
			var ok bool
			current, ok = node[token]
			if !ok {
				return nil, fmt.Errorf("missing JSON field %q", token)
			}
		case []any:
			var index int
			if _, err := fmt.Sscan(token, &index); err != nil || index < 0 || index >= len(node) || fmt.Sprint(index) != token {
				return nil, fmt.Errorf("invalid JSON list index %q", token)
			}
			current = node[index]
		default:
			return nil, fmt.Errorf("JSON parent is not a container")
		}
	}
	return current, nil
}

func feedSlot(root any, path string) (map[string]any, error) {
	value, err := valueAt(root, path)
	if err != nil {
		return nil, err
	}
	item, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("feed slot is not an object")
	}
	if item["ad_info"] != nil || item["adInfo"] != nil {
		return nil, fmt.Errorf("feed slot already has an ad")
	}
	return item, nil
}

func (Profile) PrepareJSONPatches(original json.RawMessage, patches []network.PBPatch) ([]network.PBPatch, error) {
	root, err := decodeJSON(original)
	if err != nil {
		return nil, err
	}
	result := make([]network.PBPatch, 0, len(patches))
	injected := map[string]bool{}
	for _, patch := range patches {
		switch patch.Op {
		case "assert_no_feed_ad":
			if _, err = feedSlot(root, patch.Path); err != nil {
				return nil, err
			}
			continue
		case "inject_feed_item", "inject_story_item":
			if injected[patch.Path] {
				return nil, fmt.Errorf("multiple injections target %s", patch.Path)
			}
			injected[patch.Path] = true
			item, slotErr := feedSlot(root, patch.Path)
			if slotErr != nil {
				return nil, slotErr
			}
			candidate, decodeErr := decodeJSON(patch.Value)
			if decodeErr != nil {
				return nil, decodeErr
			}
			fixture, ok := candidate.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("feed fixture is not an object")
			}
			if patch.Op == "inject_feed_item" {
				cursor, ok := item["idx"]
				if !ok {
					return nil, fmt.Errorf("feed slot lacks its pagination cursor")
				}
				fixture["idx"] = cursor
			} else if _, ok := fixture["ad_info"].(map[string]any); !ok {
				return nil, fmt.Errorf("Story fixture lacks object ad_info")
			}
			value, marshalErr := json.Marshal(fixture)
			if marshalErr != nil {
				return nil, marshalErr
			}
			patch.Op = "replace"
			patch.Value = value
			result = append(result, patch)
		case "assert_no_view_ad":
			return nil, fmt.Errorf("View PB guard cannot apply to JSON")
		default:
			result = append(result, patch)
		}
	}
	return result, nil
}

func (Profile) PreparePBPatches(registry *network.Registry, method string, message protoreflect.Message, patches []network.PBPatch) ([]network.PBPatch, error) {
	result := make([]network.PBPatch, 0, len(patches))
	for _, patch := range patches {
		switch patch.Op {
		case "assert_no_view_ad":
			if method != "/bilibili.app.viewunite.v1.View/View" {
				return nil, fmt.Errorf("View ad guard requires View/View")
			}
			if err := assertNoViewAd(registry, message); err != nil {
				return nil, err
			}
		case "assert_no_feed_ad", "inject_feed_item", "inject_story_item":
			return nil, fmt.Errorf("feed JSON operation cannot apply to PB")
		default:
			result = append(result, patch)
		}
	}
	return result, nil
}

// Only seed a controlled under-player fixture when the current View response
// has no competing ad. Unknown Any payloads fail closed.
func assertNoViewAd(registry *network.Registry, view protoreflect.Message) error {
	cmField := view.Descriptor().Fields().ByJSONName("cm")
	if cmField == nil || cmField.Message() == nil {
		return fmt.Errorf("View CM field is unavailable")
	}
	if !view.Has(cmField) {
		return nil
	}
	cm := view.Get(cmField).Message()
	for _, name := range []string{"cmUnderPlayer", "cmHalfPanel"} {
		field := cm.Descriptor().Fields().ByJSONName(name)
		if field != nil && cm.Has(field) {
			return fmt.Errorf("View already has %s", name)
		}
	}
	if field := cm.Descriptor().Fields().ByJSONName("sourceContent"); field != nil && field.IsList() && cm.Get(field).List().Len() > 0 {
		return fmt.Errorf("View already has sourceContent")
	}
	items := cm.Descriptor().Fields().ByJSONName("sourceContentItem")
	if items == nil || !items.IsList() {
		return fmt.Errorf("View sourceContentItem field is unavailable")
	}
	for i, list := 0, cm.Get(items).List(); i < list.Len(); i++ {
		item := list.Get(i).Message()
		field := item.Descriptor().Fields().ByJSONName("sourceContent")
		if field == nil || !item.Has(field) {
			continue
		}
		anyMessage := item.Get(field).Message()
		urlField := anyMessage.Descriptor().Fields().ByName("type_url")
		valueField := anyMessage.Descriptor().Fields().ByName("value")
		if urlField == nil || valueField == nil {
			return fmt.Errorf("View sourceContent Any cannot be inspected")
		}
		typeInfo, err := registry.Types.FindMessageByURL(anyMessage.Get(urlField).String())
		if err != nil {
			return fmt.Errorf("View sourceContent Any type unavailable: %w", err)
		}
		child := typeInfo.New()
		if err = (proto.UnmarshalOptions{Resolver: registry.Types}).Unmarshal(anyMessage.Get(valueField).Bytes(), child.Interface()); err != nil {
			return fmt.Errorf("View sourceContent Any invalid: %w", err)
		}
		ad := child.Descriptor().Fields().ByJSONName("adContent")
		if ad == nil || child.Has(ad) {
			return fmt.Errorf("View already has an ad or sourceContent type is unsupported")
		}
	}
	return nil
}
