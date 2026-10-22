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

type reviewRecord struct {
	Review    contracts.NetworkReview `json:"review"`
	Workspace string                  `json:"workspaceId"`
	Principal string                  `json:"principalId"`
	Policy    string                  `json:"policy"`
	Rules     []Rule                  `json:"rules"`
}

const maxWorkspaceReviews = 32
const maxWorkspaceReviewBytes = 2 * contracts.RPCRequestBytes

// Review validates the exact rules and replays only request matching against
// selected original exchanges. It never opens a listener, sends a request,
// rewrites saved traffic or changes a device binding. Its limitations are part
// of the review, rather than an implicit claim of live backend validation.
func (n *Netplane) Review(ctx context.Context, workspace, principal string, rules []Rule, flowIDs []string) (contracts.NetworkReview, error) {
	if len(rules) > 1000 || len(flowIDs) > 100 {
		return contracts.NetworkReview{}, errors.New("NETWORK_REVIEW_BUDGET")
	}
	if err := ValidateRules(ctx, rules); err != nil {
		return contracts.NetworkReview{}, err
	}
	// Freeze caller-owned maps/slices before asynchronous evidence reads.
	encoded, err := json.Marshal(rules)
	if err != nil {
		return contracts.NetworkReview{}, err
	}
	if len(encoded) > contracts.RPCRequestBytes {
		return contracts.NetworkReview{}, errors.New("NETWORK_REVIEW_BUDGET")
	}
	if err := contracts.DecodeJSON(encoded, &rules); err != nil {
		return contracts.NetworkReview{}, err
	}
	if rules == nil {
		rules = []Rule{}
	}
	pc, err := n.Evidence.PrivacyContext(ctx, workspace)
	if err != nil {
		return contracts.NetworkReview{}, err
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
		loss("REQUEST_BODY_SCHEME_PORT_NOT_MATCHED", rule.ID, "")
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
		body, item, release, err := n.Evidence.ReadOwned(ctx, flow.ExchangeRef, workspace, principal, true)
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
		if chosen := selectRule(rules, request); chosen != nil {
			sample.State, sample.RuleID, sample.Action = "matched", chosen.ID, chosen.Action
			if chosen.Action == "jsonPatch" || chosen.Action == "patch" {
				loss("BODY_TRANSFORM_NOT_REPLAYED", chosen.ID, id)
			}
		} else {
			sample.State = "passthrough"
		}
		review.Samples = append(review.Samples, sample)
	}
	var currentWorkspace contracts.Workspace
	workspaceRevision, err := n.DB.GetScoped(ctx, "workspace", workspace, workspace, &currentWorkspace)
	if err != nil {
		return contracts.NetworkReview{}, err
	}
	current, err := n.Privacy.ForWorkspace(currentWorkspace)
	if err != nil {
		return contracts.NetworkReview{}, err
	}
	if current.Fingerprint() != pc.Fingerprint() {
		return contracts.NetworkReview{}, errors.New("NETWORK_REVIEW_POLICY_CHANGED")
	}
	record := reviewRecord{Review: review, Workspace: workspace, Principal: principal, Policy: pc.Fingerprint(), Rules: rules}
	encodedRecord, err := json.Marshal(record)
	if err != nil {
		return contracts.NetworkReview{}, err
	}
	// Netplane is the single runtime owner. Admission and collection use its
	// gate only for bounded document work, never while reading traffic or
	// calling an upstream. Editing repeatedly cannot grow draft storage forever.
	n.mu.Lock()
	defer n.mu.Unlock()
	count, bytes, err := n.collectReviewsLocked(ctx, workspace, time.Now())
	if err != nil {
		return contracts.NetworkReview{}, err
	}
	if count >= maxWorkspaceReviews || len(encodedRecord) > maxWorkspaceReviewBytes-bytes {
		return contracts.NetworkReview{}, errors.New("NETWORK_REVIEW_BUDGET")
	}
	return review, n.DB.Batch(ctx, []store.Doc{
		{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &workspaceRevision, ReadOnly: true},
		{Kind: "network_review", ID: review.ReviewID, Workspace: workspace, CreateOnly: true, Value: record},
	}, "network.reviewed", review.ReviewID, map[string]any{"rulesHash": review.RulesHash})
}

func (n *Netplane) CollectReviews(ctx context.Context, workspace string, now time.Time) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	_, _, err := n.collectReviewsLocked(ctx, workspace, now)
	return err
}

func (n *Netplane) collectReviewsLocked(ctx context.Context, workspace string, now time.Time) (count, bytes int, result error) {
	if workspace == "" {
		return 0, 0, errors.New("WORKSPACE_REQUIRED")
	}
	rows, err := n.DB.List(ctx, "network_review", workspace)
	if err != nil {
		return 0, 0, err
	}
	for _, raw := range rows {
		// Avoid allocating the potentially large rules a second time just to
		// inspect expiry and ownership during routine retention.
		var head struct {
			Review    contracts.NetworkReview `json:"review"`
			Workspace string                  `json:"workspaceId"`
		}
		if err := json.Unmarshal(raw, &head); err != nil {
			return 0, 0, err
		}
		if head.Workspace != workspace || head.Review.ReviewID == "" {
			return 0, 0, errors.New("NETWORK_REVIEW_SCOPE_INVALID")
		}
		expires, err := time.Parse(time.RFC3339Nano, head.Review.ExpiresAt)
		if err != nil || !expires.After(now) {
			revision, err := n.DB.GetScoped(ctx, "network_review", head.Review.ReviewID, workspace, &head)
			if err != nil {
				return 0, 0, err
			}
			if err := n.DB.Batch(ctx, []store.Doc{{Kind: "network_review", ID: head.Review.ReviewID, Workspace: workspace, Expected: &revision, Delete: true}}, "", "", nil); err != nil {
				return 0, 0, err
			}
			continue
		}
		count++
		bytes += len(raw)
	}
	return count, bytes, nil
}

func (n *Netplane) ApplyReview(ctx context.Context, workspace, principal, reviewID string, sessions []string, expected map[string]string) (map[string]any, error) {
	var record reviewRecord
	if _, err := n.DB.GetScoped(ctx, "network_review", reviewID, workspace, &record); err != nil {
		return nil, err
	}
	if record.Workspace != workspace || record.Principal != principal || record.Review.ReviewID != reviewID {
		return nil, errors.New("FORBIDDEN")
	}
	expires, err := time.Parse(time.RFC3339Nano, record.Review.ExpiresAt)
	if err != nil || !expires.After(time.Now()) {
		return nil, errors.New("NETWORK_REVIEW_EXPIRED")
	}
	if record.Review.SchemaHash != contracts.SchemaHash || record.Review.RulesHash != rulesHash(record.Rules) {
		return nil, errors.New("NETWORK_REVIEW_CHANGED")
	}
	var currentWorkspace contracts.Workspace
	workspaceRevision, err := n.DB.GetScoped(ctx, "workspace", workspace, workspace, &currentWorkspace)
	if err != nil {
		return nil, err
	}
	pc, err := n.Privacy.ForWorkspace(currentWorkspace)
	if err != nil {
		return nil, err
	}
	if pc.Fingerprint() != record.Policy {
		return nil, errors.New("NETWORK_REVIEW_POLICY_CHANGED")
	}
	return n.apply(ctx, workspace, sessions, expected, record.Rules, workspaceRevision)
}
