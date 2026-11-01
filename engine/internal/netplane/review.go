package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Review validates the exact rules and replays only request matching against
// selected original exchanges. It never opens a listener, sends a request,
// rewrites saved traffic or changes a device binding. Its limitations are part
// of the review, rather than an implicit claim of live backend validation.
func (n *Netplane) Review(ctx context.Context, workspace, principal string, rules []Rule, flowIDs []string) (contracts.NetworkReview, error) {
	if len(rules) > 1000 || len(flowIDs) > 100 {
		return contracts.NetworkReview{}, errors.New("NETWORK_REVIEW_BUDGET")
	}
	plan, err := compileRulePlan(ctx, validationRuleMemory, workspace, rules)
	if err != nil {
		return contracts.NetworkReview{}, err
	}
	defer plan.close()
	rules = plan.rules
	encoded, err := json.Marshal(rules)
	if err != nil {
		return contracts.NetworkReview{}, err
	}
	if len(encoded) > contracts.RPCRequestBytes {
		return contracts.NetworkReview{}, errors.New("NETWORK_REVIEW_BUDGET")
	}
	if rules == nil {
		rules = []Rule{}
	}
	created := time.Now().UTC()
	review := contracts.NetworkReview{ReviewID: store.ID("review"), RulesHash: rulesHash(rules), SchemaHash: contracts.SchemaHash,
		CreatedAt: created.Format(time.RFC3339Nano), ExpiresAt: created.Add(30 * time.Minute).Format(time.RFC3339Nano),
		RuleCount: int64(len(rules)), Losses: []contracts.NetworkReviewLoss{}, Samples: []contracts.NetworkReviewSample{}}
	loss := func(code, rule, flow string) {
		review.Losses = append(review.Losses, contracts.NetworkReviewLoss{Code: code, RuleID: rule, FlowID: flow})
	}
	if len(flowIDs) == 0 {
		loss("NO_TRAFFIC_SAMPLES", "", "")
	}
	for _, rule := range rules {
		if rule.Method == "" || rule.Host == "" || rule.Path == "" {
			loss("BROAD_REQUEST_MATCH", rule.ID, "")
		}
		if len(rule.Query) > 0 {
			loss("QUERY_MATCHES_FIRST_VALUE", rule.ID, "")
		}
		if len(rule.RequestHeaders) > 0 {
			loss("HEADER_MATCHES_FIRST_VALUE", rule.ID, "")
		}
		// These fields are deliberately absent from the matcher contract.
		if rule.RequestBody == nil {
			loss("REQUEST_BODY_SCHEME_PORT_NOT_MATCHED", rule.ID, "")
		} else {
			loss("REQUEST_SCHEME_PORT_NOT_MATCHED", rule.ID, "")
		}
		if rule.Action == "mock" {
			loss("STATIC_RESPONSE_NOT_TIMING_REPLAY", rule.ID, "")
		}
		if rule.Grpc && rule.Action == "mock" {
			loss("GRPC_MOCK_UNARY_ONLY", rule.ID, "")
		}
	}
	seen := map[string]bool{}
	for _, id := range flowIDs {
		if id == "" || seen[id] {
			return contracts.NetworkReview{}, errors.New("NETWORK_REVIEW_FLOWS_INVALID")
		}
		seen[id] = true
		var flow contracts.Flow
		if _, err := n.DB.GetScoped(ctx, "flow", id, workspace, &flow); err != nil {
			return contracts.NetworkReview{}, err
		}
		if flow.FlowID != id {
			return contracts.NetworkReview{}, errors.New("FORBIDDEN")
		}
		sample := contracts.NetworkReviewSample{FlowID: id, State: "unavailable"}
		if flow.Lifecycle != "closed" || flow.Incomplete || flow.Truncated || flow.ExchangeRef == "" {
			loss("INCOMPLETE_EXCHANGE_NOT_REPLAYED", "", id)
			review.Samples = append(review.Samples, sample)
			continue
		}
		body, item, release, err := n.Evidence.ReadOwned(ctx, flow.ExchangeRef, workspace)
		if err != nil {
			return contracts.NetworkReview{}, err
		}
		var exchange contracts.NetworkExchange
		err = contracts.DecodeJSON(body, &exchange)
		release()
		if err != nil || item.Kind != "network_exchange" || item.Truncated || exchange.Version != 1 || exchange.FlowID != id || exchange.Request.Method != flow.Method {
			return contracts.NetworkReview{}, errors.New("NETWORK_REVIEW_EXCHANGE_INVALID")
		}
		request, err := http.NewRequestWithContext(ctx, exchange.Request.Method, exchange.Request.URL, nil)
		if err != nil || request.URL.Host == "" || (request.URL.Scheme != "http" && request.URL.Scheme != "https") {
			return contracts.NetworkReview{}, errors.New("NETWORK_REVIEW_EXCHANGE_INVALID")
		}
		request.Header = http.Header(exchange.Request.Headers)
		match := &requestMatch{request: request, patterns: plan.patterns}
		chosen := selectRule(rules, match)
		if plan.needsRequestBody(match) {
			if flow.RequestBodyRef == "" {
				loss("REQUEST_BODY_UNAVAILABLE", "", id)
				review.Samples = append(review.Samples, sample)
				continue
			}
			raw, _, release, err := n.Evidence.ReadOwned(ctx, flow.RequestBodyRef, workspace)
			if err != nil {
				return contracts.NetworkReview{}, err
			}
			scope := &rewriteScope{pool: n.captureMemory, workspace: workspace}
			chosen, err = plan.selectBody(ctx, match, scope, raw)
			scope.close()
			release()
			if err != nil {
				loss("REQUEST_BODY_NOT_DECODED", "", id)
				review.Samples = append(review.Samples, sample)
				continue
			}
		}
		if chosen != nil {
			sample.State, sample.RuleID, sample.Action = "matched", chosen.ID, chosen.Action
			if chosen.Action == "jsonPatch" || chosen.Action == "patch" {
				loss("BODY_TRANSFORM_NOT_REPLAYED", chosen.ID, id)
			}
		} else {
			sample.State = "passthrough"
		}
		review.Samples = append(review.Samples, sample)
	}
	return review, nil
}
