package netplane

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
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
		canonical, err := canonicalRequestFields(rule.RequestBody.Fields)
		if err != nil {
			return "", err
		}
		body := &contracts.RequestBodyMatch{MessageType: rule.RequestBody.MessageType, Fields: canonical}
		for _, array := range rule.RequestBody.Arrays {
			array.Fields, err = canonicalRequestFields(array.Fields)
			if err != nil {
				return "", err
			}
			body.Arrays = append(body.Arrays, array)
		}
		// Array clauses are AND predicates, so their authored order is immaterial.
		sort.Slice(body.Arrays, func(i, j int) bool {
			a, b := body.Arrays[i], body.Arrays[j]
			if a.Path != b.Path {
				return a.Path < b.Path
			}
			if a.MinItems != b.MinItems {
				return a.MinItems < b.MinItems
			}
			return string(a.Fields) < string(b.Fields)
		})
		predicate.RequestBody = body
		if rule.RequestBody.MessageType != "" {
			predicate.SchemaSources, predicate.SchemaRoots = rule.SchemaSources, rule.SchemaRoots
			predicate.SchemaDescriptorBase64 = rule.SchemaDescriptorBase64
		}
	}
	raw, err := json.Marshal(predicate)
	return string(raw), err
}

func canonicalRequestFields(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	value, err := strictJSON(raw)
	if err != nil {
		return nil, err
	}
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("REQUEST_FIELDS_REQUIRED")
	}
	// Predicate equality uses the same exact numeric meaning as jsonEqual.
	for path, expected := range fields {
		if number, ok := expected.(json.Number); ok {
			key, err := decimalKey(number)
			if err != nil {
				return nil, err
			}
			fields[path] = json.Number(strings.Replace(key, ":", "e", 1))
		}
	}
	return json.Marshal(fields)
}
