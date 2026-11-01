package authority

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strconv"
	"unicode/utf8"

	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
)

type nativeCollectPage struct {
	observation contracts.Observation
	surface     uiselect.ScrollSurface
	context     string
	rows        []contracts.NativeCollectedRow
	facts       []any
	rowSizes    []int
	start, end  bool
}

const nativeCollectMaxBytes = 8 << 20

// At most 100 pages contribute host-generated observation/evidence/input IDs.
// Their global arrays fit below 32 KiB. Reserve 64 KiB for these arrays and the
// result envelope; each row, including its per-page IDs, is counted exactly.
const nativeCollectMetadataReserve = 64 << 10

func within(ancestor, query any) any {
	return map[string]any{"kind": "descendant", "ancestor": ancestor, "locator": query}
}
func fieldValue(node contracts.UINode, attribute string) (any, error) {
	if containsString(node.UnavailableFields, attribute) {
		return nil, errors.New("COLLECT_FIELD_UNAVAILABLE")
	}
	switch attribute {
	case "text":
		return node.Text, nil
	case "id":
		return node.ID, nil
	case "class":
		return node.Class, nil
	case "package":
		return node.Package, nil
	case "enabled":
		return node.Enabled, nil
	case "label":
		if node.Label != nil {
			return *node.Label, nil
		}
	case "placeholder":
		if node.Placeholder != nil {
			return *node.Placeholder, nil
		}
	case "hint":
		if node.Hint != nil {
			return *node.Hint, nil
		}
	case "role":
		if node.Role != nil {
			return *node.Role, nil
		}
	case "checked":
		if node.Checked != nil {
			return *node.Checked, nil
		}
	case "selected":
		if node.Selected != nil {
			return *node.Selected, nil
		}
	case "editable":
		if node.Editable != nil {
			return *node.Editable, nil
		}
	}
	return nil, errors.New("COLLECT_FIELD_UNAVAILABLE")
}
func collectPage(observation contracts.Observation, request contracts.NativeCollectRequest) (nativeCollectPage, error) {
	page := nativeCollectPage{observation: observation, rows: []contracts.NativeCollectedRow{}}
	containers, err := uiselect.CompleteResolve(observation, request.Container)
	if err != nil {
		return page, err
	}
	if len(containers) != 1 {
		return page, errors.New("COLLECT_CONTAINER_UNAVAILABLE")
	}
	page.surface, err = uiselect.ContainerSurface(observation, containers[0])
	if err != nil {
		return page, err
	}
	layout, err := uiselect.Layout(observation)
	if err != nil {
		return page, err
	}
	visible := func(node contracts.UINode) bool {
		box, ok := layout.Clip(node)
		return ok && uiselect.ValidBounds(uiselect.Intersect(box, page.surface.Bounds))
	}
	boundaries := []bool{}
	for _, query := range []any{request.Start, request.End} {
		matches, err := uiselect.CompleteResolve(observation, within(request.Container, query))
		if err != nil {
			return page, err
		}
		if len(matches) > 1 {
			return page, errors.New("COLLECT_BOUNDARY_AMBIGUOUS")
		}
		boundaries = append(boundaries, len(matches) == 1 && visible(matches[0]))
	}
	page.start, page.end = boundaries[0], boundaries[1]
	rows, err := uiselect.CompleteResolve(observation, within(request.Container, request.RowSelector))
	if err != nil {
		return page, err
	}
	names := make([]string, 0, len(request.Fields))
	for name := range request.Fields {
		names = append(names, name)
	}
	sort.Strings(names)
	var previousCoordinate int64
	first := true
	for _, row := range rows {
		if !visible(row) {
			continue
		}
		coordinate := row.Bounds[1]
		if request.Direction == "left" || request.Direction == "right" {
			coordinate = row.Bounds[0]
		}
		if !first && coordinate <= previousCoordinate {
			return page, errors.New("COLLECT_ROW_ORDER_UNPROVEN")
		}
		first = false
		previousCoordinate = coordinate
		values := map[string]any{}
		fieldSources := map[string]int{}
		fieldValues, fieldNames := []any{}, []any{}
		fieldSizes := []int{}
		valuesBytes := 0
		for _, name := range names {
			field := request.Fields[name]
			target := row
			if field.Selector != nil {
				rowObservation := observation
				rowObservation.Tree = []contracts.UINode{row}
				matches, err := uiselect.CompleteResolve(rowObservation, within(map[string]any{"nodeId": row.NodeID}, field.Selector))
				if err != nil {
					return page, err
				}
				if len(matches) != 1 {
					return page, errors.New("COLLECT_FIELD_UNAVAILABLE")
				}
				target = matches[0]
			}
			value, err := fieldValue(target, field.Attribute)
			if err != nil {
				return page, err
			}
			values[name] = value
			// Several exported columns may read the same original native
			// attribute. Compare its bytes once per row, not once per alias.
			source := target.NodeID + "\x00" + field.Attribute
			index, exists := fieldSources[source]
			if !exists {
				index = len(fieldValues)
				fieldSources[source] = index
				fieldValues = append(fieldValues, value)
				encoded, err := json.Marshal(value)
				if err != nil {
					return page, err
				}
				fieldSizes = append(fieldSizes, len(encoded))
			}
			encodedName, err := json.Marshal(name)
			if err != nil {
				return page, err
			}
			if len(fieldNames) > 0 {
				valuesBytes++
			}
			valuesBytes += len(encodedName) + 1 + fieldSizes[index]
			fieldNames = append(fieldNames, []any{name, index})
		}
		key, ok := values[request.StableKey].(string)
		if !ok || key == "" {
			return page, errors.New("COLLECT_STABLE_KEY_UNAVAILABLE")
		}
		if utf8.RuneCountInString(key) > 200 {
			return page, errors.New("COLLECT_STABLE_KEY_INVALID")
		}
		collected := contracts.NativeCollectedRow{Key: key, Values: values, ObservationIDs: []string{observation.ObsID}}
		envelope := collected
		envelope.Values = map[string]any{}
		encoded, err := json.Marshal(envelope)
		if err != nil {
			return page, err
		}
		page.rows = append(page.rows, collected)
		page.rowSizes = append(page.rowSizes, len(encoded)+valuesBytes)
		page.facts = append(page.facts, []any{key, fieldNames, fieldValues})
	}
	container := containers[0]
	identity, _ := json.Marshal([]any{observation.AppContext, observation.TreeStructure, observation.Viewport, page.surface.Bounds, []any{container.ID, container.Class, container.Package, container.Role, container.Label}})
	page.context = string(identity)
	return page, nil
}
func sameValues(a, b map[string]any) bool {
	return reflect.DeepEqual(a, b)
}
func rowKeys(rows []contracts.NativeCollectedRow) []string {
	keys := make([]string, len(rows))
	for i, row := range rows {
		keys[i] = row.Key
	}
	return keys
}
func sameKeys(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (a *Authority) CollectNative(ctx context.Context, workspace, hold, attempt string, request contracts.NativeCollectRequest) (contracts.NativeOperationOutcome, error) {
	if err := contracts.Validate("NativeCollectRequest", request); err != nil {
		return contracts.NativeOperationOutcome{}, errors.New("COLLECT_OPTIONS_INVALID")
	}
	if _, ok := request.Fields[request.StableKey]; !ok {
		return contracts.NativeOperationOutcome{}, errors.New("COLLECT_OPTIONS_INVALID")
	}
	queries := []any{request.RowSelector, request.Container, request.Start, request.End}
	for _, field := range request.Fields {
		if field.Selector != nil {
			queries = append(queries, field.Selector)
		}
	}
	for _, query := range queries {
		if err := uiselect.ValidatePortable(query); err != nil {
			return contracts.NativeOperationOutcome{}, err
		}
	}
	bounded, cancel, err := nativeBudget(ctx, request.TimeoutMs, 30000)
	if err != nil {
		return contracts.NativeOperationOutcome{}, err
	}
	defer cancel()
	operation, prior, err := a.beginNativeOperation(bounded, workspace, hold, attempt, "collect", request.OperationID, request)
	if operation == nil || err != nil {
		return prior, err
	}
	// Page identity consumes the container's role and label in addition to
	// the requested row fields. A projected probe must read those facts too.
	attributes := []string{"role", "label", "scrollable"}
	for _, field := range request.Fields {
		attributes = append(attributes, field.Attribute)
	}
	policy, err := operation.scope.readiness(queries, attributes...)
	if err != nil {
		return operation.finish(ctx, "failed", err)
	}
	policy.capture.Keyboard = true
	direction := request.Direction
	if direction == "" {
		direction = "up"
	}
	result := contracts.NativeCollectResult{Coverage: "partial", Reason: "start_unconfirmed", Range: contracts.NativeCollectRange{Direction: direction}, Rows: []contracts.NativeCollectedRow{}, ObservationIDs: []string{}}
	operation.journal.Outcome.Collect = result
	finish := func(reason string, complete bool, err error) (contracts.NativeOperationOutcome, error) {
		result.Reason = reason
		status := "partial"
		if complete {
			result.Coverage = "complete"
			status = "succeeded"
		}
		operation.journal.Outcome.Collect = result
		outcome, saveErr := operation.finish(ctx, status, err)
		if saveErr != nil {
			return outcome, saveErr
		}
		encoded, encodeErr := json.Marshal(outcome)
		if encodeErr != nil || len(encoded) > nativeCollectMaxBytes {
			return outcome, errors.New("COLLECT_RESULT_BUDGET_INVALID")
		}
		return outcome, nil
	}
	maxPages, maxItems := request.MaxPages, request.MaxItems
	if maxPages == 0 {
		maxPages = 20
	}
	if maxItems == 0 {
		maxItems = 1000
	}
	byKey := map[string]int{}
	rowBytes := 0
	var previous *nativeCollectPage
	origin := ""
	backward := direction == "down" || direction == "right"
	for {
		var page nativeCollectPage
		_, err := operation.scope.waitCapture(bounded, true, policy, func(obs contracts.Observation) (string, bool, error) {
			var err error
			page, err = collectPage(obs, request)
			if err != nil {
				return "", false, err
			}
			facts := []any{page.surface.Signature, page.context, page.start, page.end}
			facts = append(facts, page.facts)
			signature, err := json.Marshal(facts)
			return string(signature), page.surface.Signature != "", err
		})
		if err != nil {
			reason := "interrupted"
			if errors.Is(err, context.DeadlineExceeded) {
				reason = "timeout"
			}
			if errors.Is(err, context.Canceled) {
				reason = "aborted"
			}
			return finish(reason, false, err)
		}
		if request.App != "" && request.App != page.observation.AppContext {
			return finish("interrupted", false, errors.New("APP_CONTEXT_MISMATCH"))
		}
		if origin != "" && origin != page.context {
			return finish("context_changed", false, nil)
		}
		origin = page.context
		if previous != nil && (operation.scope.sequence <= parseSequence(previous.observation.CaptureSeq) || page.observation.ObsID == previous.observation.ObsID) {
			return finish("capture_not_advanced", false, nil)
		}
		result.Pages++
		result.ObservationIDs = append(result.ObservationIDs, page.observation.ObsID)
		keys := rowKeys(page.rows)
		seen := map[string]bool{}
		for _, row := range page.rows {
			if seen[row.Key] {
				return finish("stable_key_not_unique", false, nil)
			}
			seen[row.Key] = true
			if index, exists := byKey[row.Key]; exists && !sameValues(result.Rows[index].Values, row.Values) {
				return finish("stable_key_conflict", false, nil)
			}
		}
		if previous == nil {
			result.Range.StartObserved = page.start
			if !page.start {
				return finish("start_unconfirmed", false, nil)
			}
		} else {
			before := rowKeys(previous.rows)
			overlap := min(len(before), len(keys))
			for overlap > 0 {
				equal := sameKeys(before[len(before)-overlap:], keys[:overlap])
				if backward {
					equal = sameKeys(keys[len(keys)-overlap:], before[:overlap])
				}
				if equal {
					break
				}
				overlap--
			}
			if overlap == 0 {
				return finish("ordered_overlap_unconfirmed", false, nil)
			}
			added := keys[overlap:]
			if backward {
				added = keys[:len(keys)-overlap]
			}
			for _, key := range added {
				if _, exists := byKey[key]; exists {
					return finish("order_conflict", false, nil)
				}
			}
			if len(added) == 0 && !page.end {
				return finish("no_progress", false, nil)
			}
		}
		added := []contracts.NativeCollectedRow{}
		appendRows := func() {
			if backward {
				result.Rows = append(added, result.Rows...)
			} else {
				result.Rows = append(result.Rows, added...)
			}
			for index, row := range result.Rows {
				byKey[row.Key] = index
			}
		}
		for rowIndex, row := range page.rows {
			if index, exists := byKey[row.Key]; exists {
				updated := result.Rows[index]
				updated.ObservationIDs = append(append([]string{}, updated.ObservationIDs...), page.observation.ObsID)
				encoded, err := json.Marshal(page.observation.ObsID)
				if err != nil {
					appendRows()
					return finish("interrupted", false, err)
				}
				delta := len(encoded) + 1
				if rowBytes+delta > nativeCollectMaxBytes-nativeCollectMetadataReserve {
					appendRows()
					return finish("max_bytes", false, nil)
				}
				rowBytes += delta
				result.Rows[index] = updated
				continue
			}
			if int64(len(result.Rows)+len(added)) >= maxItems {
				appendRows()
				return finish("max_items", false, nil)
			}
			extra := page.rowSizes[rowIndex]
			if len(result.Rows)+len(added) > 0 {
				extra++
			}
			if rowBytes+extra > nativeCollectMaxBytes-nativeCollectMetadataReserve {
				appendRows()
				return finish("max_bytes", false, nil)
			}
			rowBytes += extra
			added = append(added, row)
		}
		appendRows()
		result.Range.EndObserved = page.end
		if page.end {
			return finish("boundaries_and_overlap_confirmed", true, nil)
		}
		if result.Pages >= maxPages {
			return finish("max_pages", false, nil)
		}
		operation.journal.Outcome.Collect = result
		if err = operation.save(ctx); err != nil {
			return operation.journal.Outcome, err
		}
		timeout := request.TimeoutMs
		if timeout == 0 {
			timeout = 30000
		}
		params := map[string]any{"app": page.observation.AppContext, "target": map[string]any{"selector": map[string]any{"kind": "and", "locators": []any{request.Container, map[string]any{"scrollable": true}}}}, "action": map[string]any{"kind": "swipe", "direction": direction, "durationMs": int64(400)}, "timeoutMs": timeout}
		if _, err = operation.act(bounded, params); err != nil {
			return finish("interrupted", false, err)
		}
		previous = &page
	}
}

func parseSequence(sequence string) uint64 {
	value, _ := strconv.ParseUint(sequence, 10, 64)
	return value
}
