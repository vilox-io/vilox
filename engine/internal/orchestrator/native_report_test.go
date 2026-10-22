package orchestrator

import (
	"archive/zip"
	"bytes"
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/testsupport/worker"
	"dev.vilox/engine/internal/workersup"
	"encoding/base64"
	"encoding/json"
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
	*testdevice.Provider
	mu           sync.Mutex
	commands     []contracts.NativeCommand
	resets       int
	unknownReset bool
}

func (p *nativeReportProvider) Input(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.Receipt, error) {
	p.mu.Lock()
	p.commands = append(p.commands, command)
	unknown := p.unknownReset && command.Operation == "reset"
	p.mu.Unlock()
	if unknown {
		if err := p.Provider.SetInputFault(command.InputID, "disconnect"); err != nil {
			return contracts.Receipt{}, err
		}
	}
	receipt, err := p.Provider.Input(ctx, d, command)
	if err == nil && command.Operation == "reset" && receipt.Outcome == "native_settled_ok" {
		p.mu.Lock()
		p.resets++
		p.mu.Unlock()
	}
	return receipt, err
}

func (p *nativeReportProvider) Observe(ctx context.Context, d contracts.Device) (providers.RawObservation, error) {
	observation, err := p.Provider.Observe(ctx, d)
	if err != nil {
		return observation, err
	}
	p.mu.Lock()
	reset := p.resets > 0
	p.mu.Unlock()
	if !reset {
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

// Runs the actual orchestration/supervisor/author-operation/authority path. The
// fake provider is explicit isolated transport; none of this is device proof.
func nativeReportRun(t *testing.T, unknownReset bool) (*Orchestrator, *nativeReportProvider, contracts.Run) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	keys := privacy.NewMemoryKeys()
	priv := privacy.New(keys)
	ev, err := evidence.New(db, priv)
	if err != nil {
		t.Fatal(err)
	}
	fakeProvider, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fakeProvider.Close() })
	provider := &nativeReportProvider{Provider: fakeProvider, unknownReset: unknownReset}
	auth := authz.New(db, keys)
	a := authority.New(db, ev, priv, []providers.Provider{provider})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	net := netplane.New(db, ev, priv)
	t.Cleanup(func() { net.Close() })
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	script := `import fs from 'node:fs';const s=JSON.parse(fs.readFileSync(process.argv[3],'utf8'));const t=s.manifest.find(t=>t.testId===process.argv[4]);const response=await fetch(process.env.VILOX_SOCKET,{method:'POST',headers:{authorization:'Bearer '+process.env.VILOX_ATTEMPT_TOKEN,'content-type':'application/json'},body:JSON.stringify({attemptId:process.env.VILOX_ATTEMPT_ID,operation:'check.ui',params:{obligationId:'visible',matcher:'text',selector:{id:'login'},expected:'登录'}})});if(!response.ok)throw Error('host rejected operation');await response.json();console.log(JSON.stringify({testId:t.testId,hash:t.hash,status:'completed',error:'',fenced:false}));`
	bootstrap := testworker.Write(t, "export const isolated=true;\n", script)
	sup := &workersup.Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
	identity, err := sup.Identity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	test := workersup.ManifestTest{TestID: "login", Title: "login after reset", Hash: "native-report-fixture"}
	test.Options.Requires = map[string]json.RawMessage{"visible": json.RawMessage(`"ui"`)}
	test.Options.TimeoutMs = 5000
	test.Options.Retry = 1
	test.Options.Reset = map[string]string{"android": "app-data"}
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
	config := map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}}, "frozenInstallArtifacts": artifacts}
	snapshot := workersup.Snapshot{FlowSelectors: json.RawMessage(`[]`), Version: "1.0.0", ProtocolVersion: "1.0.0", RuntimeHash: identity.SDKHash, BundleHash: workersup.Hash(nil), Manifest: []workersup.ManifestTest{test}, Config: config}
	raw, _ := json.Marshal(snapshot)
	suffix := `,"hash":""}`
	if string(raw[len(raw)-len(suffix):]) != suffix {
		t.Fatal("snapshot hash suffix changed")
	}
	snapshot.Hash = workersup.Hash(append(raw[:len(raw)-len(suffix)], '}'))
	raw, _ = json.Marshal(snapshot)
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err = os.WriteFile(path, raw, 0400); err != nil {
		t.Fatal(err)
	}
	definition := workersup.Definition{WorkspaceID: "w", SnapshotPath: path, SnapshotHash: workersup.Hash(raw), Runtime: identity, Manifest: snapshot.Manifest, Config: config}
	definition.DefinitionHash = workersup.DefinitionIdentity("w", definition.SnapshotHash, identity, artifacts)
	w := contracts.Workspace{WorkspaceID: "w", Root: t.TempDir(), Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Privacy: map[string]any{}}
	foreign := contracts.NativeInput{InputID: "another-run-input", OwnerID: "another-run", DeviceID: "fake-device", Operation: "install", Settlement: "settled_ok"}
	if err = db.Batch(ctx, []store.Doc{{Kind: "workspace", ID: "w", Workspace: "w", Value: w}, {Kind: "definition", ID: definition.DefinitionHash, Workspace: "w", Value: definition}, {Kind: "case_version", ID: "case:1", Workspace: "w", Value: contracts.CaseVersion{WorkspaceID: "w", CaseID: "case", Version: 1, DefinitionHash: definition.DefinitionHash}}, {Kind: "input", ID: foreign.InputID, Workspace: "w", Value: foreign}}, "fixture", "native-report", nil); err != nil {
		t.Fatal(err)
	}
	o := New(db, a, auth, ev, net, sup, priv)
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
			http.Error(writer, "operation failed", http.StatusBadRequest)
			return
		}
		json.NewEncoder(writer).Encode(result)
	}))
	t.Cleanup(server.Close)
	sup.Socket = server.URL
	run, err := o.Start(ctx, "w", definition.DefinitionHash, []string{"fake-device"}, "regression", false, false)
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
	o, provider, run := nativeReportRun(t, false)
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
		if input.OwnerID != run.RunID || input.Settlement != "settled_ok" || input.Receipt.InputID != input.InputID || input.Receipt.TerminalBasis == "" {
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
	if link.PreviousAttemptID != view.Attempts[0].AttemptID || link.AttemptID != view.Attempts[1].AttemptID || link.ResetInputID != view.Attempts[0].ResetReceipt || byInput[link.ResetInputID].AttemptID != link.PreviousAttemptID {
		t.Fatal("retry has no exact successful-reset cause", link, view.Attempts)
	}
	provider.mu.Lock()
	commands := append([]contracts.NativeCommand{}, provider.commands...)
	provider.mu.Unlock()
	if len(commands) != 3 || commands[0].Operation != "install" || commands[1].Operation != "reset" || commands[2].Operation != "reset" {
		t.Fatal("unexpected native request replay", commands)
	}
	archive, err := o.Evidence.ExportDownload(ctx, "w", run.RunID, "isolated-human", "share", report, "")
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
		if err != nil || len(data) == 0 || privacy.Hash(data) != chunk.Sha256 {
			t.Fatal("invalid report archive chunk", err)
		}
		archiveBody.Write(data)
		offset += int64(len(data))
	}
	if privacy.Hash(archiveBody.Bytes()) != archive.Sha256 {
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
		if err != nil || privacy.Hash(payload) != exported["manifestHash"] || len(exported["nativeInputs"].([]any)) != 3 || len(exported["retryLinks"].([]any)) != 1 {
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
	input.Reconciliations = append(input.Reconciliations, input.Receipt)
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
	o, _, run := nativeReportRun(t, true)
	if len(run.AttemptIDs) != 1 || run.Verdict.Headline != "fail" || !contains(run.Verdict.Flags, "input_uncertain") {
		t.Fatal("unknown reset retried or erased an earlier valid failure", run)
	}
	var attempt contracts.Attempt
	if _, err := o.Store.Get(ctx, "attempt", run.AttemptIDs[0], &attempt); err != nil {
		t.Fatal(err)
	}
	if attempt.ResetReceipt != "" || len(attempt.Inputs) != 1 || attempt.Inputs[0].Operation != "reset" || attempt.Inputs[0].AttemptID != attempt.AttemptID || attempt.Inputs[0].Settlement != "unknown_maybe_dispatched" {
		t.Fatal("unknown reset lost its actual attempt/input identity", attempt)
	}
	input := attempt.Inputs[0]
	found := false
	for _, closure := range attempt.Cleanup {
		if closure.Kind == "device_reset" && closure.Status == "unresolved" && closure.Metadata["inputId"] == input.InputID {
			found = true
		}
	}
	if !found {
		t.Fatal("reset outcome gap has no native input cause", attempt.Cleanup)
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
