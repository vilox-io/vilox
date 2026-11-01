package netplane

import (
	"context"
	"errors"
	"io"
	"net/http/httptrace"
	"strings"
	"sync"
	"testing"
	"time"
)

func typedPlanRule() Rule {
	return Rule{ID: "typed", Action: "mock", Status: 200, Body: `{"label":"fixed"}`,
		MessageType: "test.Value", SchemaSources: map[string]string{"value.proto": typedSchema["value.proto"]}, SchemaRoots: []string{"value.proto"}}
}

func usedRuleMemory(pool *captureMemory) int {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	return pool.used
}

func TestCompiledPlanSharesDescriptorsAndRetainsImmutableRevision(t *testing.T) {
	pool := nMemoryForTest()
	rule := typedPlanRule()
	patch := typedPatchRule("response", "failClosed")
	plan, err := compileRulePlan(context.Background(), pool, "w", []Rule{rule, patch})
	if err != nil {
		t.Fatal(err)
	}
	defer plan.close()
	if plan.compilations != 1 || plan.compiled[rule.ID].schemas != plan.compiled[patch.ID].schemas {
		t.Fatal("schema compiled more than once inside binding")
	}
	rule.SchemaSources["value.proto"] = "invalid changed source"
	rule.SchemaRoots[0] = "other.proto"
	rule.Body = `{"label":"changed"}`
	if !strings.Contains(plan.rules[0].SchemaSources["value.proto"], "message Value") || plan.rules[0].Body != `{"label":"fixed"}` {
		t.Fatal("binding retained caller-owned mutable rules")
	}
	reader, _, err := mockReader(plan.rules[0], plan.compiled[rule.ID])
	if err != nil {
		t.Fatal(err)
	}
	actual, _ := io.ReadAll(reader)
	decoded, err := plan.compiled[rule.ID].schemas.ToJSON("test.Value", actual)
	if err != nil || !strings.Contains(string(decoded), "fixed") {
		t.Fatal(string(decoded), err)
	}
}

func TestCompiledBindingMockAndPatchDoNotReenterCompiler(t *testing.T) {
	n := setupNet(t)
	rule := typedPlanRule()
	patch := typedPatchRule("response", "failClosed")
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{rule, patch}})
	if err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	binding := n.listeners[session.SessionID].current
	n.mu.Unlock()
	// Occupy every compiler slot: any compilation in the hot path would block
	// these HTTP requests until their deadline instead of serving fixed bytes.
	for i := 0; i < cap(protoCompilers); i++ {
		protoCompilers <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(protoCompilers); i++ {
			<-protoCompilers
		}
	}()
	client := proxyClient(t, session)
	client.Timeout = 2 * time.Second
	defer client.CloseIdleConnections()
	var group sync.WaitGroup
	failures := make(chan error, 16)
	for i := 0; i < 16; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			response, err := client.Get("http://mock.invalid/value")
			if err != nil {
				failures <- err
				return
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err == nil && (response.StatusCode != 200 || len(body) == 0) {
				err = errors.New("fixed mock response missing")
			}
			if err == nil {
				scope := &rewriteScope{pool: n.captureMemory, workspace: "w"}
				_, err = scope.patch(context.Background(), binding.Rules[1], binding.plan.compiled[patch.ID], body, "", "")
				scope.close()
			}
			failures <- err
		}()
	}
	group.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if binding.plan.compilations != 1 {
		t.Fatal("hot requests changed plan")
	}
}

func TestRulePlanRetiresOnlyAfterLastOriginalProducer(t *testing.T) {
	pool := nMemoryForTest()
	plan, err := compileRulePlan(context.Background(), pool, "w", []Rule{typedPlanRule()})
	if err != nil {
		t.Fatal(err)
	}
	b := (&Netplane{}).newBinding("device", "session", "owner", "manual", plan, "1", &networkEnvironment{})
	if !b.enter() {
		t.Fatal("producer rejected")
	}
	trace := newOutgoingTrace(b)
	hooks := httptrace.ContextClientTrace(trace.context(context.Background()))
	hooks.GotConn(httptrace.GotConnInfo{})
	b.stop()
	b.Active.Add(-1)
	trace.returnedFromTransport()
	if usedRuleMemory(pool) == 0 || len(plan.compiled) == 0 {
		t.Fatal("retired while transport writer still active")
	}
	if b.enter() {
		t.Fatal("stopped binding readmitted")
	}
	hooks.WroteRequest(httptrace.WroteRequestInfo{})
	select {
	case <-b.Active.done:
	case <-time.After(time.Second):
		t.Fatal("producer completion did not retire allocation")
	}
	if usedRuleMemory(pool) != 0 || b.Rules != nil || plan.compiled != nil {
		t.Fatal("compiled binding memory retained")
	}
	b.stop()
	if usedRuleMemory(pool) != 0 {
		t.Fatal("duplicate stop double-released plan")
	}
}

func TestRulePlanConcurrentBudgetAndFailedAdmissionRelease(t *testing.T) {
	rule := typedPlanRule()
	probe := nMemoryForTest()
	plan, err := compileRulePlan(context.Background(), probe, "w", []Rule{rule})
	if err != nil {
		t.Fatal(err)
	}
	charge := usedRuleMemory(probe)
	plan.close()
	pool := newCaptureMemory(charge*3+2<<20, charge+2<<20+32768)
	seed, err := compileRulePlan(context.Background(), pool, "w", []Rule{rule})
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	results := make(chan *rulePlan, 12)
	for i := 0; i < 12; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			p, _ := compileRulePlan(context.Background(), pool, "w", []Rule{rule})
			results <- p
		}()
	}
	group.Wait()
	close(results)
	admitted := 0
	for p := range results {
		if p != nil {
			admitted++
			p.close()
		}
	}
	seed.close()
	if admitted != 0 || usedRuleMemory(pool) != 0 {
		t.Fatal("concurrent admission or failed compile leaked budget", admitted, usedRuleMemory(pool))
	}
	bad := typedPlanRule()
	bad.SchemaSources["value.proto"] = "not valid protobuf"
	if _, err := compileRulePlan(context.Background(), probe, "w", []Rule{bad}); err == nil || usedRuleMemory(probe) != 0 {
		t.Fatal("failed compile retained charge", err, usedRuleMemory(probe))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := compileRulePlan(ctx, probe, "w", []Rule{rule}); !errors.Is(err, context.Canceled) || usedRuleMemory(probe) != 0 {
		t.Fatal("canceled compile retained charge", err)
	}
}

func TestCompilerAdmissionHonorsCancellationAndInputBudget(t *testing.T) {
	for i := 0; i < cap(protoCompilers); i++ {
		protoCompilers <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	_, err := CompileProto(ctx, typedSchema, []string{"value.proto"})
	cancel()
	for i := 0; i < cap(protoCompilers); i++ {
		<-protoCompilers
	}
	if !errors.Is(err, context.DeadlineExceeded) || usedRuleMemory(protoCompileMemory) != 0 {
		t.Fatal(err, usedRuleMemory(protoCompileMemory))
	}
	if _, err := CompileProto(context.Background(), map[string]string{"large.proto": strings.Repeat(" ", 3<<20)}, []string{"large.proto"}); err == nil {
		t.Fatal("unbudgeted compiler input admitted")
	}
}

func TestCompiledEmptyTypedMockIsValid(t *testing.T) {
	rule := typedPlanRule()
	rule.Body = `{}`
	plan, err := compileRulePlan(context.Background(), nMemoryForTest(), "w", []Rule{rule})
	if err != nil {
		t.Fatal(err)
	}
	defer plan.close()
	reader, size, err := mockReader(plan.rules[0], plan.compiled[rule.ID])
	if err != nil || size != 0 {
		t.Fatal(size, err)
	}
	if body, err := io.ReadAll(reader); err != nil || len(body) != 0 {
		t.Fatal(body, err)
	}
}

func BenchmarkTypedMockCompiledPlan(b *testing.B) {
	rule := typedPlanRule()
	for _, mode := range []string{"compile_each_response", "binding_wire_reader"} {
		b.Run(mode, func(b *testing.B) {
			plan, err := compileRulePlan(context.Background(), nMemoryForTest(), "bench", []Rule{rule})
			if err != nil {
				b.Fatal(err)
			}
			defer plan.close()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if mode == "compile_each_response" {
					if _, err := mockBody(context.Background(), rule); err != nil {
						b.Fatal(err)
					}
				} else {
					reader, _, err := mockReader(plan.rules[0], plan.compiled[rule.ID])
					if err != nil {
						b.Fatal(err)
					}
					if _, err = io.Copy(io.Discard, reader); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
