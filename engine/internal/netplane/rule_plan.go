package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strconv"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

var errRuleMemory = errors.New("NETWORK_RULE_MEMORY_BUDGET_EXCEEDED")

// Rule plans have a separate explicit budget from traffic capture: an admitted
// static mock must not change its response when capture buffers are exhausted.
// Compiler scratch is separately admitted in CompileProto. Reservations for the
// immutable rule graph/descriptors and wire bytes live until the binding's last
// producer retires, including CONNECT and outgoing transport writers.
var validationRuleMemory = newCaptureMemory(contracts.MaxCaptureMemoryBytes, contracts.MaxWorkspaceCaptureMemoryBytes)

type compiledRule struct {
	state          *compiledState
	schemas        *Schemas
	wire           []byte
	mock           bool
	request        *requestMatcher
	requestHeaders *networkEnvironment
}

type rulePlan struct {
	rules        []Rule
	compiled     map[string]*compiledRule
	compilations int
	releases     []func()
	once         sync.Once
	requestBody  bool
	patterns     map[string]*regexp.Regexp
	requestHosts []string // Exact alternatives for a request observation plan.
}

func (p *rulePlan) close() {
	p.once.Do(func() {
		p.rules, p.compiled, p.patterns = nil, nil, nil
		for _, release := range p.releases {
			release()
		}
		p.releases = nil
	})
}

// Bound cloning before JSON marshaling. Eight bytes per string byte cover JSON
// escaping plus its retained copy; container entries include allocation overhead.
// This is an admission charge, not a measurement of the Go allocator's RSS.
func ruleGraphCharge(value reflect.Value, remaining int) (int, error) {
	charge := 64
	switch value.Kind() {
	case reflect.String:
		if value.Len() > remaining/8 {
			return 0, errRuleMemory
		}
		charge += value.Len() * 8
	case reflect.Pointer, reflect.Interface:
		if !value.IsNil() {
			return ruleGraphCharge(value.Elem(), remaining)
		}
	case reflect.Slice, reflect.Array:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			if value.Len() > remaining/8 {
				return 0, errRuleMemory
			}
			charge += value.Len() * 8
			break
		}
		for i := 0; i < value.Len(); i++ {
			n, err := ruleGraphCharge(value.Index(i), remaining-charge)
			if err != nil {
				return 0, err
			}
			charge += n
		}
	case reflect.Map:
		iter := value.MapRange()
		for iter.Next() {
			for _, item := range []reflect.Value{iter.Key(), iter.Value()} {
				n, err := ruleGraphCharge(item, remaining-charge)
				if err != nil {
					return 0, err
				}
				charge += n
			}
		}
	case reflect.Struct:
		for i := 0; i < value.NumField(); i++ {
			n, err := ruleGraphCharge(value.Field(i), remaining-charge)
			if err != nil {
				return 0, err
			}
			charge += n
		}
	}
	if charge > remaining {
		return 0, errRuleMemory
	}
	return charge, nil
}

func compileRulePlan(ctx context.Context, pool *captureMemory, workspace string, rules []Rule) (*rulePlan, error) {
	charge, err := ruleGraphCharge(reflect.ValueOf(rules), contracts.MaxWorkspaceCaptureMemoryBytes)
	if err != nil {
		return nil, err
	}
	if !pool.acquire(workspace, charge) {
		return nil, errRuleMemory
	}
	release := func() { pool.release(workspace, charge) }
	raw, err := json.Marshal(rules)
	if err != nil {
		release()
		return nil, err
	}
	var frozen []Rule
	if err = json.Unmarshal(raw, &frozen); err != nil {
		release()
		return nil, err
	}
	return compileFrozenRulePlan(ctx, pool, workspace, frozen, release)
}

// State responses are views of the caller-isolated parent graph. Copying that
// graph through JSON again duplicates every immutable payload and charges its
// serialization bound twice. Only the child plan's new records belong here;
// shared strings/maps/slices stay covered until the parent closes this child.
func compileStateResponsePlan(ctx context.Context, pool *captureMemory, workspace string, rule Rule) (*rulePlan, error) {
	// The response rules plus the state's appended response/compiled/count
	// slices include their growth capacity. Map entries and generated IDs have
	// a per-response allowance; schema/wire allocations are admitted below.
	overhead := int(reflect.TypeFor[rulePlan]().Size()+reflect.TypeFor[compiledState]().Size()) + 256
	perResponse := int(3*reflect.TypeFor[Rule]().Size()+reflect.TypeFor[compiledRule]().Size()+2*reflect.TypeFor[*compiledRule]().Size()+2*reflect.TypeFor[int64]().Size()) + 256
	if len(rule.State.Sequence) > (contracts.MaxWorkspaceCaptureMemoryBytes-overhead)/perResponse {
		return nil, errRuleMemory
	}
	charge := overhead + len(rule.State.Sequence)*perResponse
	if !pool.acquire(workspace, charge) {
		return nil, errRuleMemory
	}
	responses := make([]Rule, len(rule.State.Sequence))
	for i, step := range rule.State.Sequence {
		responses[i] = responseRule(rule, step.Response)
		responses[i].ID = "state-response-" + strconv.Itoa(i)
	}
	return compileFrozenRulePlan(ctx, pool, workspace, responses, func() { pool.release(workspace, charge) })
}

// Both entry points admit their graph before allocation. Frozen response views
// still pass the same shape, schema, matcher and wire validation as root rules.
func compileFrozenRulePlan(ctx context.Context, pool *captureMemory, workspace string, rules []Rule, releaseGraph func()) (_ *rulePlan, err error) {
	p := &rulePlan{rules: rules, compiled: map[string]*compiledRule{}, patterns: map[string]*regexp.Regexp{}, releases: []func(){releaseGraph}}
	defer func() {
		if err != nil {
			p.close()
		}
	}()
	reserve := func(size int) error {
		if !pool.acquire(workspace, size) {
			return errRuleMemory
		}
		p.releases = append(p.releases, func() { pool.release(workspace, size) })
		return nil
	}
	if err = validateRuleShapes(p.rules); err != nil {
		return nil, err
	}
	schemas := map[string]*Schemas{}
	schemaFor := func(rule Rule) (*Schemas, error) {
		charge, err := protoSchemaCharge(rule.SchemaSources, rule.SchemaRoots, rule.SchemaDescriptorBase64)
		if err != nil {
			return nil, err
		}
		keyBytes, _ := json.Marshal([]any{rule.SchemaSources, rule.SchemaRoots, rule.SchemaDescriptorBase64})
		key := digest.Hash(keyBytes)
		if cached := schemas[key]; cached != nil {
			return cached, nil
		}
		if err = reserve(charge); err != nil {
			return nil, err
		}
		compiled, err := LoadProto(ctx, rule.SchemaSources, rule.SchemaRoots, rule.SchemaDescriptorBase64)
		if err != nil {
			return nil, err
		}
		schemas[key] = compiled
		p.compilations++
		return compiled, nil
	}
	states := map[string]string{}
	statePrograms := map[string]*compiledState{}
	for _, rule := range p.rules {
		if rule.URL != "" {
			if err := validateReplayURL(rule.URL); err != nil {
				return nil, err
			}
		}
		p.requestBody = p.requestBody || rule.RequestBodySHA256 != ""
		if rule.PathRegex != "" {
			if rule.Path != "" {
				return nil, errors.New("NETWORK_PATH_MATCH_EXCLUSIVE")
			}
			pattern, e := regexp.Compile(rule.PathRegex)
			if e != nil {
				return nil, e
			}
			p.patterns[rule.PathRegex] = pattern
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		entry := &compiledRule{}
		entry.requestHeaders, err = compileRequestHeaderRewrite(rule)
		if err != nil {
			return nil, err
		}
		if rule.RequestBody != nil {
			p.requestBody = true
			reserveFields := func(fields json.RawMessage) error {
				bound, err := jsonScratchBound(fields)
				if err != nil {
					return err
				}
				return reserve(bound)
			}
			if len(rule.RequestBody.Fields) != 0 {
				if err = reserveFields(rule.RequestBody.Fields); err != nil {
					return nil, err
				}
			}
			for _, array := range rule.RequestBody.Arrays {
				if err = reserveFields(array.Fields); err != nil {
					return nil, err
				}
			}
		}
		if rule.RequestBody != nil && rule.RequestBody.MessageType != "" {
			entry.schemas, err = schemaFor(rule)
			if err != nil {
				return nil, err
			}
		}
		entry.request, err = compileRequestMatcher(rule, entry.schemas)
		if err != nil {
			return nil, err
		}
		if rule.State != nil {
			hash := stateProgramHash(rule.State)
			state := statePrograms[hash]
			if state == nil {
				var plan *rulePlan
				state, plan, err = compileState(ctx, pool, workspace, rule)
				if err != nil {
					return nil, err
				}
				p.releases = append(p.releases, plan.close)
				p.compilations += plan.compilations
				statePrograms[hash] = state
			}
			if id := rule.State.StateID; id != "" {
				if prior := states[id]; prior != "" && prior != state.hash {
					return nil, errors.New("NETWORK_MOCK_STATE_PROGRAM_CONFLICT")
				}
				states[id] = state.hash
			}
			entry.state = state
			p.compiled[rule.ID] = entry
			continue
		}
		if rule.Action == "patch" || rule.Action == "mock" && rule.MessageType != "" && rule.BodyBase64 == "" {
			entry.schemas, err = schemaFor(rule)
			if err != nil {
				return nil, err
			}
		}
		if rule.Action == "mock" {
			scope := &rewriteScope{pool: pool, workspace: workspace}
			if rule.MessageType != "" && rule.BodyBase64 == "" {
				// Account dynamic message construction plus serialization/gzip
				// scratch; the final wire capacity then belongs to this plan.
				release, e := scope.scratch(len(rule.Body)*32 + 2<<20)
				if e != nil {
					return nil, e
				}
				body, e := mockBodyWithSchemas(ctx, rule, entry.schemas)
				if e == nil && len(body) > maxCapturedBody {
					e = errRewriteSize
				}
				if e == nil {
					e = reserve(cap(body))
				}
				if e == nil {
					entry.wire, entry.mock = body, true
				}
				release()
				if e != nil {
					return nil, e
				}
			} else {
				e := validateMockWire(ctx, rule, scope)
				scope.close()
				if e != nil {
					return nil, e
				}
			}
		}
		p.compiled[rule.ID] = entry
	}
	return p, nil
}

// Keep the existing Add/Load producer contract, while attaching allocation
// retirement to the same producer count. A stopped binding cannot enter again;
// nested transport producers remain covered by their still-active parent.
type bindingActivity struct {
	mu      sync.Mutex
	count   int64
	stopped bool
	done    chan struct{}
	release func()
}

func (a *bindingActivity) Add(delta int64) int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.count += delta
	a.finish()
	return a.count
}
func (a *bindingActivity) Load() int64 { a.mu.Lock(); defer a.mu.Unlock(); return a.count }
func (a *bindingActivity) retire() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopped = true
	a.finish()
}
func (a *bindingActivity) finish() {
	if a.stopped && a.count == 0 && a.release != nil {
		a.release()
		a.release = nil
		close(a.done)
	}
}
