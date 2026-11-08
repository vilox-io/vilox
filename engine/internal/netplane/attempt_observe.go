package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// ObserveAttempt consumes one bounded event range. Delivery is at least once:
// later response publications may repeat an already completed request. A caller
// owns its cursor, deduplication and accumulated completeness independently.
func (n *Netplane) ObserveAttempt(ctx context.Context, workspace, bindingID string, q contracts.AttemptNetObserveParams) (contracts.NetworkRequestObservation, error) {
	result := contracts.NetworkRequestObservation{BindingID: bindingID, Requests: []contracts.NetworkCapturedRequest{}, PendingFlowIDs: []string{}, ResolvedFlowIDs: []string{}, Complete: true}
	if q.TimeoutMs != nil && *q.TimeoutMs > int64((1<<63-1)/time.Millisecond) {
		return result, errors.New("NETWORK_REQUEST_TIMEOUT_UNREPRESENTABLE")
	}
	plan, err := compileRulePlan(ctx, n.ruleMemory, workspace, []Rule{requestMatchRule(q.Match)})
	if err != nil {
		return result, err
	}
	defer plan.close()
	binding, _, err := n.lockAttemptBinding(ctx, workspace, bindingID)
	if err != nil {
		return result, err
	}
	binding.admission.Unlock()
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(binding.ctx, cancel)
	defer stop()
	nativeCapture, err := n.AttemptCaptureRequired(readCtx, workspace, bindingID)
	if err != nil {
		result.Complete = false
		return result, err
	}
	queryCtx := readCtx
	if q.TimeoutMs != nil && *q.TimeoutMs > 0 {
		var cancelBudget context.CancelFunc
		queryCtx, cancelBudget = context.WithTimeout(readCtx, time.Duration(*q.TimeoutMs)*time.Millisecond)
		defer cancelBudget()
	}
	if q.AfterSeq != nil {
		result.AfterSeq = *q.AfterSeq
	}
	for {
		wake := n.DB.Wake()
		changed := false
		hostChangedDuringSync := false
		_, _, err := n.DB.Snapshot(queryCtx, func(read context.Context) (any, error) {
			if _, err := n.attemptScopeGuards(read, workspace, binding); err != nil {
				return nil, err
			}
			seq, err := n.DB.Seq(read)
			if err != nil {
				return nil, err
			}
			high, err := strconv.ParseInt(seq, 10, 64)
			if err != nil {
				return nil, err
			}
			if result.AfterSeq > high {
				return nil, errors.New("NETWORK_OBSERVATION_CURSOR_AHEAD")
			}
			changes, cursor, _, err := n.DB.NetworkFlowChanges(read, workspace, bindingID, result.AfterSeq, 100)
			if err != nil {
				return nil, err
			}
			changed = len(changes) != 0
			result.ReadAt = store.Now()
			envelope, err := json.Marshal(result)
			if err != nil {
				return nil, err
			}
			// Reserve the actual empty envelope and any growth of the int64
			// cursor's decimal representation. Request and ID bytes follow below.
			retainedBytes := len(envelope) + 20
			for _, change := range changes {
				var flow contracts.Flow
				if err := contracts.DecodeJSON(change.Body, &flow); err != nil {
					return nil, err
				}
				if flow.BindingID != bindingID {
					return nil, errors.New("NETWORK_FACT_BINDING_MISMATCH")
				}
				value, err := n.evaluateRequest(read, workspace, flow, plan, &contracts.NetworkCaptureDecode{Format: "base64"}, true)
				if err != nil {
					return nil, err
				}
				id, err := json.Marshal(flow.FlowID)
				if err != nil {
					return nil, err
				}
				additionalBytes := len(id) + 1
				if value.matched {
					encoded, err := json.Marshal(value.request)
					if err != nil {
						return nil, err
					}
					additionalBytes += len(encoded) + 1
				}
				// End this batch before a candidate would exceed the existing
				// RPC envelope. Its publication remains after the returned cursor.
				if retainedBytes+additionalBytes > contracts.RPCResponseBytes {
					if len(result.Requests)+len(result.PendingFlowIDs)+len(result.ResolvedFlowIDs) == 0 {
						return nil, errors.New("NETWORK_REQUEST_RESULT_TOO_LARGE")
					}
					return nil, nil
				}
				retainedBytes += additionalBytes
				if value.matched {
					result.Requests = append(result.Requests, value.request)
				}
				if value.pending && (flow.Lifecycle == "open" || flow.Lifecycle == "") {
					result.PendingFlowIDs = append(result.PendingFlowIDs, flow.FlowID)
				} else {
					result.ResolvedFlowIDs = append(result.ResolvedFlowIDs, flow.FlowID)
					result.Complete = result.Complete && !value.pending
				}
				result.AfterSeq = change.Sequence
			}
			result.AfterSeq = cursor
			var from int64
			if q.AfterSeq != nil {
				from = *q.AfterSeq
			}
			coverage, err := n.requestCaptureCoverage(read, workspace, bindingID, from, cursor)
			if err != nil {
				return nil, err
			}
			result.Complete = result.Complete && !coverage.Gap
			changed = changed || coverage.Gap
			encoded, err := json.Marshal(result)
			if err != nil {
				return nil, err
			}
			if len(encoded) > contracts.RPCResponseBytes {
				return nil, errors.New("NETWORK_REQUEST_RESULT_TOO_LARGE")
			}
			return nil, nil
		})
		if err != nil {
			if nativeCapture {
				result.Complete = false
			}
			if readCtx.Err() != nil {
				return result, readCtx.Err()
			}
			// A budget interrupted catch-up rather than a completed idle read.
			// Return its error; temporary range uncertainty is not terminal loss.
			return result, err
		}
		if nativeCapture {
			var from int64
			if q.AfterSeq != nil {
				from = *q.AfterSeq
			}
			var gap bool
			wake, gap, hostChangedDuringSync, err = n.syncAttemptCaptureFacts(queryCtx, workspace, binding, from, result.AfterSeq)
			if err != nil {
				result.Complete = false
				if readCtx.Err() != nil {
					return result, readCtx.Err()
				}
				return result, err
			}
			result.Complete = result.Complete && !gap
			changed = changed || gap
		}
		if changed || q.TimeoutMs != nil && *q.TimeoutMs == 0 {
			return result, nil
		}
		if hostChangedDuringSync {
			continue
		}
		select {
		case <-queryCtx.Done():
			if nativeCapture {
				result.Complete = false
			}
			if readCtx.Err() != nil {
				return result, readCtx.Err()
			}
			if nativeCapture {
				if err := n.SyncAttemptCapture(queryCtx, workspace, bindingID); err != nil {
					return result, err
				}
				return result, queryCtx.Err()
			}
			return result, nil
		case <-wake:
		}
	}
}
