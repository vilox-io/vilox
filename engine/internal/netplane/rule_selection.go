package netplane

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

// ValidateRuleSelection checks an authored request rule set after ValidateRules.
// Compiled response alternatives and saved rule libraries are not request sets.
func ValidateRuleSelection(rules []Rule) error {
	predicates := map[string]string{}
	for _, rule := range rules {
		predicate, err := rulePredicateKey(rule)
		if err != nil {
			return err
		}
		if first, exists := predicates[predicate]; exists {
			return fmt.Errorf("NETWORK_RULE_UNREACHABLE: %s duplicates %s", rule.ID, first)
		}
		predicates[predicate] = rule.ID
	}
	return nil
}

// Equal predicates have equal specificity, so only the earlier rule can run.
// Response actions and sequence state do not change that selection.
func rulePredicateKey(rule Rule) (string, error) {
	headers := map[string]string{}
	for name, value := range rule.RequestHeaders {
		headers[http.CanonicalHeaderKey(name)] = value
	}
	predicate := Rule{Method: strings.ToUpper(rule.Method), URL: rule.URL, RequestBodySHA256: rule.RequestBodySHA256, Host: strings.ToLower(rule.Host),
		Path: rule.Path, PathRegex: rule.PathRegex, RequestHeaders: headers, Query: rule.Query, RequestBody: rule.RequestBody}
	if rule.RequestBody != nil {
		var fields any
		decoder := json.NewDecoder(strings.NewReader(string(rule.RequestBody.Fields)))
		decoder.UseNumber()
		if err := decoder.Decode(&fields); err != nil {
			return "", err
		}
		canonical, err := json.Marshal(fields)
		if err != nil {
			return "", err
		}
		predicate.RequestBody = &contracts.RequestBodyMatch{MessageType: rule.RequestBody.MessageType, Fields: canonical}
		if rule.RequestBody.MessageType != "" {
			predicate.SchemaSources, predicate.SchemaRoots = rule.SchemaSources, rule.SchemaRoots
		}
	}
	raw, err := json.Marshal(predicate)
	return string(raw), err
}
