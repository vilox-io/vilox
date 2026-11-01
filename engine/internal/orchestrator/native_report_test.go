package orchestrator

import (
	"archive/zip"
	"bytes"
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/testsupport/worker"
	"dev.vilox/engine/internal/workersup"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

type nativeReportProvider struct {
	*testdevice.Multi
	mu             sync.Mutex
	commands       []contracts.NativeCommand
	resets         int
	unknownReset   bool
	interruptTap   bool
	tapInterrupted bool
	failTap        bool
	stableText     bool
	blockedClose   bool
	tapTarget      int
	tapDevice      string
	taps           map[string]int
	lifecycle      []string
}

func (p *nativeReportProvider) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.mu.Lock()
	p.commands = append(p.commands, command)
	unknown := false
	if command.Operation == "tap" {
		p.taps[d.DeviceID]++
		if p.interruptTap && !p.tapInterrupted && (p.tapDevice == "" || p.tapDevice == d.DeviceID) && p.taps[d.DeviceID] == p.tapTarget {
			unknown = true
			p.tapInterrupted = true
		}
	}
	p.mu.Unlock()
	if unknown {
		if err := p.Devices[d.DeviceID].SetInputFault(command.RequestID, "disconnect"); err != nil {
			return contracts.NativeExecutionReply{}, err
		}
	}
	reply, err := p.Multi.Execute(ctx, d, command)
	if err == nil && p.failTap && command.Operation == "tap" && reply.Status == "completed" {
		reply.Status, reply.Code = "failed", "FIXTURE_NATIVE_FAILED"
	}
	return reply, err
}

func (p *nativeReportProvider) ExecuteTool(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.Receipt, error) {
	p.mu.Lock()
	p.commands = append(p.commands, command)
	unknown := p.unknownReset && command.Operation == "reset"
	p.mu.Unlock()
	if unknown {
		if err := p.Devices[d.DeviceID].SetInputFault(command.RequestID, "disconnect"); err != nil {
			return contracts.Receipt{}, err
		}
	}
	receipt, err := p.Multi.ExecuteTool(ctx, d, command)
	if err == nil && command.Operation == "reset" && receipt.Outcome == "native_settled_ok" {
		p.mu.Lock()
		p.resets++
		p.mu.Unlock()
	}
	return receipt, err
}

func (p *nativeReportProvider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	observation, err := p.Multi.Observe(ctx, d, projection, options)
	if err != nil {
		return observation, err
	}
	p.mu.Lock()
	reset := p.resets > 1
	p.mu.Unlock()
	if !reset && !p.stableText {
		var capture contracts.NativeCaptureEvidence
		if err := contracts.DecodeJSON(observation.Capture, &capture); err != nil {
			return observation, err
		}
		for index := range observation.Tree {
			if observation.Tree[index].ID == "login" {
				observation.Tree[index].Text = "before-reset"
			}
		}
		// Project the independently materialized second fixture sample too;
		// copying the modified main tree would fabricate the native bookend.
		for index := range capture.PeerTree {
			if capture.PeerTree[index].ID == "login" {
				capture.PeerTree[index].Text = "before-reset"
			}
		}
		observation.Capture, err = json.Marshal(capture)
	}
	return observation, err
}

func (p *nativeReportProvider) ObserveCandidate(ctx context.Context, d contracts.Device, options providers.CaptureOptions) (contracts.NativeCandidate, error) {
	value, err := p.Multi.ObserveCandidate(ctx, d, options)
	if err != nil {
		return value, err
	}
	p.mu.Lock()
	reset := p.resets > 1
	p.mu.Unlock()
	if !reset && !p.stableText {
		for index := range value.Tree {
			if value.Tree[index].ID == "login" {
				value.Tree[index].Text = "before-reset"
			}
		}
	}
	return value, nil
}

func (p *nativeReportProvider) PlanPreparation(ctx context.Context, r contracts.PreparationRecord, _ providers.Preparation) (contracts.PreparationRecord, error) {
	providers.AddStep(&r, "test_bind", "native_executor")
	return r, nil
}

func (p *nativeReportProvider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	result, err := p.Multi.ExecutePreparation(ctx, r, index)
	if err == nil {
		result.Resources = providers.FinishedResources(r, index, "isolated-native-executor-started:"+r.PreparationID, true)
		p.mu.Lock()
		p.lifecycle = append(p.lifecycle, "prepare:"+r.PreparationID)
		p.mu.Unlock()
	}
	return result, err
}

func (p *nativeReportProvider) ClosePreparationResource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	if p.blockedClose && (p.tapDevice == "" || p.tapDevice == r.DeviceID) {
		return "", errors.New("ISOLATED_EXECUTOR_CLOSURE_UNCONFIRMED")
	}
	proof, err := p.Multi.ClosePreparationResource(ctx, r, resource)
	if err == nil {
		p.mu.Lock()
		p.lifecycle = append(p.lifecycle, "close:"+r.PreparationID)
		p.mu.Unlock()
	}
	return proof, err
}

// Runs the actual orchestration/supervisor/author-operation/authority path. The
// fake provider is explicit isolated transport; none of this is device proof.
type nativeRunOptions struct {
	unknownReset, interruptTap, recoverTap, nextCase bool
	firstFailure                                     string
	threeCases, blockedClose, twoDevices             bool
}

func nativeReportRun(t *testing.T, options nativeRunOptions) (*Orchestrator, *nativeReportProvider, contracts.Run) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	count := 1
	if options.twoDevices {
		count = 2
	}
	fakeProvider, err := testdevice.NewMulti(t.TempDir(), count)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(fakeProvider.Close)
	provider := &nativeReportProvider{Multi: fakeProvider, unknownReset: options.unknownReset, interruptTap: options.interruptTap, failTap: options.firstFailure == "native", stableText: options.threeCases, blockedClose: options.blockedClose, tapTarget: 1, taps: map[string]int{}}
	if options.threeCases {
		provider.tapTarget = 2
	}
	devices := []string{"fake-device"}
	if options.twoDevices {
		devices = []string{"fake-device-1", "fake-device-2"}
		provider.tapDevice = devices[0]
	}
	auth := authz.New(db)
	a := authority.New(db, ev, []providers.Provider{provider})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	net := netplane.New(db, ev)
	t.Cleanup(func() { net.Close() })
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	script := `import fs from 'node:fs';const s=JSON.parse(fs.readFileSync(process.argv[3],'utf8'));const t=s.manifest.find(t=>t.testId===process.argv[4]);const response=await fetch(process.env.VILOX_SOCKET,{method:'POST',headers:{authorization:'Bearer '+process.env.VILOX_ATTEMPT_TOKEN,'content-type':'application/json'},body:JSON.stringify({attemptId:process.env.VILOX_ATTEMPT_ID,operation:'check.ui',params:{obligationId:'visible',matcher:'text',selector:{id:'login'},expected:'登录'}})});if(!response.ok)throw Error('host rejected operation');await response.json();emitResult({testId:t.testId,hash:t.hash,status:'completed',error:'',fenced:false});`
	if options.interruptTap {
		script = `import fs from 'node:fs';const s=JSON.parse(fs.readFileSync(process.argv[3],'utf8'));const t=s.manifest.find(t=>t.testId===process.argv[4]);const id=process.env.VILOX_ATTEMPT_ID;
 const call=async(operation,params)=>{const response=await fetch(process.env.VILOX_SOCKET,{method:'POST',headers:{authorization:'Bearer '+process.env.VILOX_ATTEMPT_TOKEN,'content-type':'application/json'},body:JSON.stringify({attemptId:id,operation,params})});const body=await response.json();if(!response.ok)throw Error(body.error.code);return body};
 const failures=[];try{await call('launch',{inputId:id+':launch'});await call('tap',{inputId:id+':tap',selector:{id:'login'}});await call('check.ui',{obligationId:'visible',matcher:'text',selector:{id:'login'},expected:'登录'})}catch(error){failures.push({stage:'body',index:0,code:error.message})}
 emitResult({testId:t.testId,hash:t.hash,status:'completed',error:'',fenced:false,failures});`
	}
	if options.firstFailure != "" {
		script = `import fs from 'node:fs';const s=JSON.parse(fs.readFileSync(process.argv[3],'utf8'));const t=s.manifest.find(t=>t.testId===process.argv[4]);const id=process.env.VILOX_ATTEMPT_ID;
 const call=async(operation,params)=>{const response=await fetch(process.env.VILOX_SOCKET,{method:'POST',headers:{authorization:'Bearer '+process.env.VILOX_ATTEMPT_TOKEN,'content-type':'application/json'},body:JSON.stringify({attemptId:id,operation,params})});const body=await response.json();if(!response.ok)throw Error(body.error.code);return body};
 const mode=` + strconv.Quote(options.firstFailure) + `;const failures=[];
 try{await call('launch',{inputId:id+':launch'});
 if(t.testId==='login'){
  if(mode==='fixture'){await call('fixture.open',{name:'business'});await call('fixture.close',{name:'business',status:'unresolved'});throw Error('FIXTURE_CLEANUP_UNRESOLVED');}
  if(mode==='observation')throw Error('OBSERVATION_CAPTURE_CHANGED');
  if(mode==='native')await call('tap',{inputId:id+':tap',selector:{id:'login'}});
  if(mode==='timeout'){setInterval(()=>{},1000);await new Promise(()=>{});}
 }
 await call('check.ui',{obligationId:'visible',matcher:'text',selector:{id:'login'},expected:t.testId==='login'?'wrong':'登录'});
 }catch(error){failures.push({stage:'body',index:0,code:error.message})}
 emitResult({testId:t.testId,hash:t.hash,status:'completed',error:'',fenced:false,failures});`
	}
	bootstrap := testworker.Write(t, "export const isolated=true;\n", script)
	sup := &workersup.Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
	t.Cleanup(func() {
		if err := sup.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	test := workersup.ManifestTest{TestID: "login", Title: "login after reset", Hash: "native-report-fixture"}
	test.Options.Requires = map[string]json.RawMessage{"visible": json.RawMessage(`"ui"`)}
	test.Options.TimeoutMs = 5000
	test.Options.Retry = 1
	test.Options.Reset = map[string]string{"android": "app-data"}
	if options.interruptTap || options.firstFailure != "" {
		test.Options.Retry = 0
	}
	if options.firstFailure == "timeout" {
		test.Options.TimeoutMs = 1000
	}
	if options.recoverTap {
		test.Options.Recovery.Max = 1
		test.Options.Recovery.Baseline = "reset"
		test.Options.Recovery.TimeoutMs = 2000
	}
	artifactBytes := []byte("isolated install artifact, not a real APK")
	artifactHash := workersup.Hash(artifactBytes)
	artifactDir := filepath.Join(db.Root, "install-assets")
	if err = os.MkdirAll(artifactDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(artifactDir, artifactHash+".apk"), artifactBytes, 0400); err != nil {
		t.Fatal(err)
	}
	artifacts := []map[string]any{{"platform": "android", "runtimeKinds": []string{"physical", "simulator"}, "sha256": artifactHash, "extension": ".apk", "size": strconv.Itoa(len(artifactBytes))}}
	config := map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}}, "frozenInstallArtifacts": artifacts, "run": map[string]any{"timeouts": map[string]any{"lifecycleSettle": "2s"}}}
	manifest := []workersup.ManifestTest{test}
	if options.nextCase {
		next := test
		next.TestID, next.Title = "next", "next case on the same device"
		next.Options.TimeoutMs = 5000
		manifest = append(manifest, next)
	}
	if options.threeCases {
		manifest = nil
		for _, id := range []string{"before", "interrupted", "after"} {
			entry := test
			entry.TestID, entry.Title = id, id
			manifest = append(manifest, entry)
		}
	}
	snapshot := workersup.Snapshot{Version: "1.0.0", ProtocolVersion: contracts.ProtocolVersion, BundleHash: workersup.Hash(nil), Manifest: manifest, Config: config}
	raw, _ := json.Marshal(snapshot)
	valueHash, hashErr := workersup.SnapshotHash(raw)
	if hashErr != nil {
		t.Fatal(hashErr)
	}
	snapshot.Hash = valueHash
	raw, _ = json.Marshal(snapshot)
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err = os.WriteFile(path, raw, 0400); err != nil {
		t.Fatal(err)
	}
	definition := workersup.Definition{WorkspaceID: "w", SnapshotPath: path, SnapshotHash: workersup.Hash(raw), Manifest: snapshot.Manifest, Config: config}
	definition.DefinitionHash = workersup.DefinitionIdentity("w", definition.SnapshotHash, artifacts)
	w := contracts.Workspace{WorkspaceID: "w", Root: t.TempDir(), Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}
	foreign := contracts.NativeInput{InputID: "another-run-input", OwnerID: "another-run", DeviceID: "fake-device", Operation: "install", Settlement: "settled_ok"}
	if err = db.Batch(ctx, []store.Doc{{Kind: "workspace", ID: "w", Workspace: "w", Value: w}, {Kind: "definition", ID: definition.DefinitionHash, Workspace: "w", Value: definition}, {Kind: "case_version", ID: "case:1", Workspace: "w", Value: contracts.CaseVersion{WorkspaceID: "w", CaseID: "case", Version: 1, DefinitionHash: definition.DefinitionHash}}, {Kind: "input", ID: foreign.InputID, Workspace: "w", Value: foreign}}, "fixture", "native-report", nil); err != nil {
		t.Fatal(err)
	}
	if options.interruptTap || options.firstFailure != "" {
		for _, device := range devices {
			if _, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	o := New(db, a, auth, ev, net, sup)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		principal, err := auth.Authenticate(request.Context(), request.Header.Get("Authorization"))
		if err != nil {
			http.Error(writer, "unauthorized", http.StatusUnauthorized)
			return
		}
		var call struct {
			AttemptID string         `json:"attemptId"`
			Operation string         `json:"operation"`
			Params    map[string]any `json:"params"`
		}
		if json.NewDecoder(request.Body).Decode(&call) != nil {
			http.Error(writer, "invalid call", http.StatusBadRequest)
			return
		}
		result, err := o.Op(request.Context(), principal, "w", call.AttemptID, call.Operation, call.Params)
		if err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(writer).Encode(map[string]any{"error": map[string]any{"code": err.Error()}})
			return
		}
		json.NewEncoder(writer).Encode(result)
	}))
	t.Cleanup(server.Close)
	sup.Socket = server.URL
	run, err := o.Start(ctx, "w", definition.DefinitionHash, devices, "regression", false, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { o.Cancel(ctx, "w", run.RunID) })
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		run, err = o.Status(ctx, "w", run.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if run.SealedAt != "" {
			return o, provider, run
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("run did not seal: %+v", run)
	return nil, nil, contracts.Run{}
}

func TestRunReportFreezesInstallResetAndRetryProvenance(t *testing.T) {
	ctx := context.Background()
	o, provider, run := nativeReportRun(t, nativeRunOptions{})
	if run.Verdict.Headline != "flaky" || run.Verdict.ExitCode != 4 || len(run.AttemptIDs) != 2 {
		t.Fatal("failed first attempt did not reset and retry", run)
	}
	report, err := o.Report(ctx, "w", run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(report)
	var view struct {
		NativeScope        RunNativeScope          `json:"nativeScope"`
		NativeInputs       []contracts.NativeInput `json:"nativeInputs"`
		NativeInputOrigins []NativeInputOrigin     `json:"nativeInputOrigins"`
		RetryLinks         []NativeRetryLink       `json:"retryLinks"`
		Attempts           []contracts.Attempt     `json:"attempts"`
	}
	if err = json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	if len(view.NativeInputs) != 3 || len(view.NativeInputOrigins) != 3 || len(view.RetryLinks) != 1 || len(view.NativeScope.Holds) != 1 {
		t.Fatalf("managed native facts omitted or another run included: %s", raw)
	}
	byInput := map[string]contracts.NativeInput{}
	for _, input := range view.NativeInputs {
		if input.OwnerID != run.RunID || !contracts.CompletedInput(input) {
			t.Fatalf("native receipt identity or terminal fact changed: %+v", input)
		}
		byInput[input.InputID] = input
	}
	install, resets := 0, 0
	for _, origin := range view.NativeInputOrigins {
		input := byInput[origin.InputID]
		if origin.RunID != run.RunID || origin.HoldID != view.NativeScope.Holds[0].HoldID || input.InputID == "" {
			t.Fatal(origin)
		}
		switch origin.Purpose {
		case "install":
			install++
			if origin.AttemptID != "" || input.Operation != "install" {
				t.Fatal(origin, input)
			}
		case "reset":
			resets++
			if origin.AttemptID == "" || input.AttemptID != origin.AttemptID || input.Operation != "reset" {
				t.Fatal(origin, input)
			}
		}
	}
	if install != 1 || resets != 2 || len(view.Attempts[0].Inputs) != 1 || len(view.Attempts[1].Inputs) != 1 {
		t.Fatal("install should run once; each sealed attempt must contain its reset", view)
	}
	link := view.RetryLinks[0]
	if link.PreviousAttemptID != view.Attempts[0].AttemptID || link.AttemptID != view.Attempts[1].AttemptID || link.BaselineInputID != view.Attempts[1].BaselineInputID || byInput[link.BaselineInputID].AttemptID != link.AttemptID {
		t.Fatal("retry has no exact successful-reset cause", link, view.Attempts)
	}
	provider.mu.Lock()
	commands := append([]contracts.NativeCommand{}, provider.commands...)
	provider.mu.Unlock()
	if len(commands) != 3 || commands[0].Operation != "install" || commands[1].Operation != "reset" || commands[2].Operation != "reset" {
		t.Fatal("unexpected native request replay", commands)
	}
	archive, err := o.Evidence.ExportDownload(ctx, "w", run.RunID, "isolated-human", report)
	if err != nil {
		t.Fatal(err)
	}
	var archiveBody bytes.Buffer
	for offset := int64(0); offset < archive.ByteLength; {
		chunk, releaseRead, err := o.Evidence.ReadArchive(ctx, "w", "isolated-human", archive.ArchiveID, offset)
		if err != nil {
			t.Fatal(err)
		}
		data, err := base64.StdEncoding.DecodeString(chunk.Base64)
		releaseRead()
		if err != nil || len(data) == 0 || digest.Hash(data) != chunk.Sha256 {
			t.Fatal("invalid report archive chunk", err)
		}
		archiveBody.Write(data)
		offset += int64(len(data))
	}
	if digest.Hash(archiveBody.Bytes()) != archive.Sha256 {
		t.Fatal("report archive hash differs")
	}
	z, err := zip.NewReader(bytes.NewReader(archiveBody.Bytes()), int64(archiveBody.Len()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = o.Evidence.CloseArchive(ctx, "w", "isolated-human", archive.ArchiveID) })
	found := false
	for _, file := range z.File {
		if file.Name != "report.json" {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		var exported map[string]any
		if err = json.Unmarshal(data, &exported); err != nil {
			t.Fatal(err)
		}
		payload, err := base64.StdEncoding.DecodeString(exported["sealedPayloadBase64"].(string))
		if err != nil || digest.Hash(payload) != exported["manifestHash"] || len(exported["nativeInputs"].([]any)) != 3 || len(exported["retryLinks"].([]any)) != 1 {
			t.Fatal("export lost native provenance or matching manifest", exported, err)
		}
		found = true
	}
	if !found {
		t.Fatal("export omitted report")
	}
	// Later reconciliation is a new ledger fact, never a rewrite of the sealed
	// report snapshot and the attempts it contains.
	input := view.NativeInputs[0]
	input.ErrorCode = "later diagnostic"
	if err = o.Store.Put(ctx, "input", input.InputID, "w", input); err != nil {
		t.Fatal(err)
	}
	again, err := o.Report(ctx, "w", run.RunID)
	if err != nil || again["manifestHash"] != report["manifestHash"] || again["sealedPayloadBase64"] != report["sealedPayloadBase64"] {
		t.Fatal("historical native report was rewritten", err)
	}
	t.Logf("run=%s/%d; installs=%d resets=%d nativeInputs=%d retryLinks=%d", run.Verdict.Headline, run.Verdict.ExitCode, install, resets, len(view.NativeInputs), len(view.RetryLinks))
}

func TestUnknownResetKeepsInputIdentityAndStopsRetry(t *testing.T) {
	ctx := context.Background()
	o, _, run := nativeReportRun(t, nativeRunOptions{unknownReset: true})
	if len(run.AttemptIDs) != 1 || run.Verdict.Headline != "undetermined" || !contains(run.Verdict.Flags, "interrupted") {
		t.Fatal("unknown reset retried or erased an earlier valid failure", run)
	}
	var attempt contracts.Attempt
	if _, err := o.Store.Get(ctx, "attempt", run.AttemptIDs[0], &attempt); err != nil {
		t.Fatal(err)
	}
	if attempt.BaselineInputID != "" || len(attempt.Inputs) != 1 || attempt.Inputs[0].Operation != "reset" || attempt.Inputs[0].AttemptID != attempt.AttemptID || attempt.Inputs[0].Settlement != "interrupted" {
		t.Fatal("unknown reset lost its actual attempt/input identity", attempt)
	}
	input := attempt.Inputs[0]
	if attempt.Lifecycle != "interrupted" {
		t.Fatal("baseline interruption did not end the attempt", attempt)
	}
	for _, closure := range attempt.Cleanup {
		if closure.Kind == "device_reset" {
			t.Fatal("reset has a second synthetic owner", closure)
		}
	}
	report, err := o.Report(ctx, "w", run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(report["nativeInputs"])
	var inputs []contracts.NativeInput
	json.Unmarshal(encoded, &inputs)
	if len(inputs) != 2 || len(report["retryLinks"].([]any)) != 0 {
		t.Fatal("unknown input omitted or fabricated retry", string(encoded), report["retryLinks"])
	}
	for _, actual := range inputs {
		if actual.InputID == input.InputID && actual.Settlement == input.Settlement && actual.AttemptID == attempt.AttemptID {
			return
		}
	}
	t.Fatal("report fabricated certainty for unknown reset", inputs)
}
