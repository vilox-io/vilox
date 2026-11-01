package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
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

func compileRulePlan(ctx context.Context, pool *captureMemory, workspace string, rules []Rule) (_ *rulePlan, err error) {
	p := &rulePlan{compiled: map[string]*compiledRule{}, patterns: map[string]*regexp.Regexp{}}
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
	charge, err := ruleGraphCharge(reflect.ValueOf(rules), contracts.MaxWorkspaceCaptureMemoryBytes)
	if err != nil {
		return nil, err
	}
	if err = reserve(charge); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(rules)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &p.rules); err != nil {
		return nil, err
	}
	if err = validateRuleShapes(p.rules); err != nil {
		return nil, err
	}
	schemas := map[string]*Schemas{}
	schemaFor := func(rule Rule) (*Schemas, error) {
		charge, err := protoSchemaCharge(rule.SchemaSources, rule.SchemaRoots)
		if err != nil {
			return nil, err
		}
		keyBytes, _ := json.Marshal([]any{rule.SchemaSources, rule.SchemaRoots})
		key := digest.Hash(keyBytes)
		if cached := schemas[key]; cached != nil {
			return cached, nil
		}
		if err = reserve(charge); err != nil {
			return nil, err
		}
		compiled, err := CompileProto(ctx, rule.SchemaSources, rule.SchemaRoots)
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
			bound, e := jsonScratchBound(rule.RequestBody.Fields)
			if e != nil {
				return nil, e
			}
			if err = reserve(bound); err != nil {
				return nil, err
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
