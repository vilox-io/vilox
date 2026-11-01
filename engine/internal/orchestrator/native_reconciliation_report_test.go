package orchestrator

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// Only the device query is isolated. Admission, durable reconciliation, capture
// publication, report reading, retention, leases and ZIP export are production.
type supplementQueryProvider struct {
	providers.Provider
	result              contracts.NativeActResult
	queries, dispatches int
}

func (p *supplementQueryProvider) Platform() string { return "android" }
func (p *supplementQueryProvider) Execute(context.Context, contracts.Device, contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.dispatches++
	return contracts.NativeExecutionReply{}, errors.New("unexpected replay")
}
func (p *supplementQueryProvider) QueryAct(_ context.Context, _ contracts.Device, q contracts.NativeActQuery) (contracts.NativeActQueryResult, error) {
	p.queries++
	if q.ActionID != p.result.ActionID || q.SessionID != p.result.SessionID {
		return contracts.NativeActQueryResult{}, errors.New("wrong original identity")
	}
	return contracts.NativeActQueryResult{ActionID: q.ActionID, Status: "finished", Result: p.result}, nil
}

type supplementFixture struct {
	o        *Orchestrator
	root     string
	input    contracts.NativeInput
	run      contracts.Run
	provider *supplementQueryProvider
	sealed   []byte
}

func newSupplementFixture(t *testing.T) *supplementFixture {
	t.Helper()
	var imageBytes bytes.Buffer
	if err := png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	input := contracts.NativeInput{InputID: "input_original", OwnerID: "run_original", HoldID: "hold_original", DeviceID: "device_original", Epoch: "7", SessionID: "session_original", PayloadHash: digest.Hash([]byte("exact original command identity")), Operation: "act", CertaintyMode: "native_rpc", StudioState: "dispatching", Settlement: "interrupted", CreatedAt: "2026-10-30T00:00:00Z", Payload: map[string]any{"app": "dev.vilox.fixture", "capture": "afterScreenshot", "account": json.Number("9007199254740993")}}
	run := contracts.Run{RunID: input.OwnerID, WorkspaceID: "w", DeviceIDs: []string{input.DeviceID}, AttemptIDs: []string{}, Lifecycle: "sealing", CreatedAt: input.CreatedAt, Verdict: contracts.Verdict{Headline: "incomplete"}}
	p := &supplementQueryProvider{result: contracts.NativeActResult{ActionID: input.InputID, SessionID: input.SessionID, Effect: "applied", Timing: contracts.NativeActTiming{Resolve: 1, Act: 1}, After: contracts.NativeActAfter{Screenshot: base64.StdEncoding.EncodeToString(imageBytes.Bytes()), CaptureSeq: "capture-original", AppContext: "dev.vilox.fixture"}}}
	f := &supplementFixture{root: t.TempDir(), input: input, run: run, provider: p}
	f.open(t)
	t.Cleanup(func() {
		if f.o != nil {
			f.o.Store.Close()
		}
	})
	docs := []store.Doc{
		{Kind: "workspace", ID: "w", Workspace: "w", Value: contracts.Workspace{WorkspaceID: "w", Root: t.TempDir(), Policy: map[string]any{}, Evidence: map[string]any{}}},
		{Kind: "run", ID: run.RunID, Workspace: "w", Value: run},
		{Kind: "input", ID: input.InputID, Workspace: "w", Value: input},
		{Kind: "hold", ID: input.HoldID, Workspace: "w", Value: contracts.Hold{HoldID: input.HoldID, WorkspaceID: "w", OwnerID: run.RunID, OwnerKind: "run", DeviceID: input.DeviceID, Epoch: input.Epoch, SessionID: input.SessionID, State: "released"}},
		{Kind: "device", ID: input.DeviceID, Value: contracts.Device{DeviceID: input.DeviceID, Platform: "android", Epoch: input.Epoch, SessionID: input.SessionID, HoldID: input.HoldID}},
		{Kind: "principal", ID: "operator", Value: authz.Principal{ID: "operator", Kind: "operator", Scopes: []string{"run"}, Workspaces: []string{"w"}}},
	}
	if err := f.o.Store.Batch(context.Background(), docs, "test.fixture", "", nil); err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *supplementFixture) open(t *testing.T) {
	t.Helper()
	db, err := store.Open(f.root)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	f.o = &Orchestrator{Store: db, Evidence: ev, Authority: authority.New(db, ev, []providers.Provider{f.provider})}
}
func (f *supplementFixture) reopen(t *testing.T) {
	t.Helper()
	if err := f.o.Store.Close(); err != nil {
		t.Fatal(err)
	}
	f.o = nil
	f.open(t)
}
func (f *supplementFixture) seal(t *testing.T) {
	t.Helper()
	f.run.SealedAt = "2026-10-31T00:00:00Z"
	f.run.Lifecycle = "sealed"
	payload := map[string]any{"workspaceId": "w", "run": f.run, "nativeScope": RunNativeScope{RunID: f.run.RunID, WorkspaceID: "w", Holds: []RunNativeHold{{HoldID: f.input.HoldID, DeviceID: f.input.DeviceID, Epoch: f.input.Epoch}}}, "nativeInputs": []contracts.NativeInput{f.input}, "nativeInputOrigins": []NativeInputOrigin{{InputID: f.input.InputID, RunID: f.run.RunID, HoldID: f.input.HoldID, DeviceID: f.input.DeviceID, Purpose: "run"}}, "evidenceManifest": []contracts.EvidenceItem{}, "notice": "原始 Unknown 不改写"}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	f.sealed = raw
	payload["manifestHash"], payload["sealedPayloadBase64"] = digest.Hash(raw), base64.StdEncoding.EncodeToString(raw)
	if err := f.o.Store.Batch(context.Background(), []store.Doc{{Kind: "run", ID: f.run.RunID, Workspace: "w", Value: f.run}, {Kind: "report", ID: f.run.RunID, Workspace: "w", Value: payload}}, "test.seal", f.run.RunID, nil); err != nil {
		t.Fatal(err)
	}
}
func (f *supplementFixture) reconcile(t *testing.T) contracts.InputReconciliation {
	t.Helper()
	proof, err := f.o.Authority.ReconcileInput(context.Background(), "w", "operator", f.input.InputID, 0)
	if err != nil || proof.Status != "resolved" || proof.Result == nil || proof.Result.Effect != "applied" || len(proof.EvidenceRefs) != 1 {
		t.Fatal(proof, err)
	}
	if f.provider.dispatches != 0 {
		t.Fatal("reconciliation replayed original action")
	}
	f.assertPrivateLedgerMetadata(t)
	return proof
}
func (f *supplementFixture) report(t *testing.T) (map[string]any, contracts.NativeReconciliationSupplement) {
	t.Helper()
	view, err := f.o.Report(context.Background(), "w", f.run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if view["manifestHash"] != digest.Hash(f.sealed) || view["sealedPayloadBase64"] != base64.StdEncoding.EncodeToString(f.sealed) {
		t.Fatal("original seal changed")
	}
	var original contracts.NativeInput
	if _, err := f.o.Store.GetInWorkspace(context.Background(), "input", f.input.InputID, "w", &original); err != nil || !sameReportJSON(original, f.input) {
		t.Fatal("original Unknown input changed", original, err)
	}
	supplement, ok := view["nativeReconciliationSupplement"].(contracts.NativeReconciliationSupplement)
	if !ok {
		t.Fatal("missing supplement", view)
	}
	body, err := base64.StdEncoding.DecodeString(supplement.SupplementPayloadBase64)
	if err != nil || digest.Hash(body) != supplement.SupplementHash || supplement.OriginalManifestHash != digest.Hash(f.sealed) || supplement.AsOf == "" {
		t.Fatal(supplement, err)
	}
	return view, supplement
}
func supplementArchive(t *testing.T, f *supplementFixture, view map[string]any) map[string][]byte {
	t.Helper()
	ctx := context.Background()
	archive, err := f.o.Evidence.ExportDownload(ctx, "w", f.run.RunID, "viewer", view)
	if err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	for offset := int64(0); offset < archive.ByteLength; {
		chunk, release, err := f.o.Evidence.ReadArchive(ctx, "w", "viewer", archive.ArchiveID, offset)
		if err != nil {
			t.Fatal(err)
		}
		body, err := base64.StdEncoding.DecodeString(chunk.Base64)
		release()
		if err != nil || len(body) == 0 || digest.Hash(body) != chunk.Sha256 {
			t.Fatal(chunk, err)
		}
		raw.Write(body)
		offset += int64(len(body))
	}
	if digest.Hash(raw.Bytes()) != archive.Sha256 {
		t.Fatal("archive hash mismatch")
	}
	z, err := zip.NewReader(bytes.NewReader(raw.Bytes()), int64(raw.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, file := range z.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[file.Name] = body
	}
	var manifest struct {
		Objects map[string]string `json:"objects"`
	}
	if err := contracts.DecodeJSON(files["manifest.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	for path, hash := range manifest.Objects {
		if digest.Hash(files[path]) != hash {
			t.Fatal("archive object hash mismatch", path)
		}
	}
	return files
}
func TestNativeReconciliationReportLateQuerySurvivesRestartAndOfflineExport(t *testing.T) {
	f := newSupplementFixture(t)
	ctx := context.Background()
	f.seal(t)
	f.reopen(t)
	before, err := f.o.Report(ctx, "w", f.run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := before["nativeReconciliationSupplement"]; ok {
		t.Fatal("invented late proof")
	}
	proof := f.reconcile(t)
	f.reopen(t)
	view, supplement := f.report(t)
	if len(supplement.Inputs) != 1 || len(supplement.EvidenceManifest) != 1 || len(supplement.MissingEvidenceRefs) != 0 || supplement.Inputs[0].Proof.Result.Effect != "applied" || supplement.Inputs[0].Proof.Result.After.Screenshot != "" || len(supplement.Inputs[0].Proof.Result.After.TreeDiff) != 0 {
		t.Fatal(supplement)
	}
	lease, err := f.o.Evidence.OpenView(ctx, "w", "viewer", f.run.RunID, view)
	if err != nil {
		t.Fatal(err)
	}
	if len(lease.EvidenceIDs) != 1 || lease.EvidenceIDs[0] != proof.EvidenceRefs[0] {
		t.Fatal("view lost supplemental evidence", lease)
	}
	files := supplementArchive(t, f, view)
	var exported map[string]any
	if err := contracts.DecodeJSON(files["report.json"], &exported); err != nil {
		t.Fatal(err)
	}
	exact, err := base64.StdEncoding.DecodeString(exported["sealedPayloadBase64"].(string))
	if err != nil || !bytes.Equal(exact, f.sealed) || !bytes.Contains(exact, []byte("9007199254740993")) || !bytes.Contains(exact, []byte(`"headline": "incomplete"`)) || !bytes.Contains(exact, []byte(`"settlement": "interrupted"`)) {
		t.Fatal("ZIP rewrote original report", string(exact), err)
	}
	var separate contracts.NativeReconciliationSupplement
	if err := contracts.DecodeJSON(files["native-reconciliation.json"], &separate); err != nil || separate.SupplementHash != supplement.SupplementHash {
		t.Fatal(separate, err)
	}
	id := proof.EvidenceRefs[0]
	if digest.Hash(files["evidence/"+id]) != supplement.EvidenceManifest[0].Hash {
		t.Fatal("exact captured bytes missing")
	}
	match := regexp.MustCompile(`<script id="report-data" type="application/octet-stream">([^<]*)</script>`).FindSubmatch(files["index.html"])
	if len(match) != 2 {
		t.Fatal("offline report absent")
	}
	embedded, err := base64.StdEncoding.DecodeString(string(match[1]))
	if err != nil || !bytes.Equal(embedded, files["report.json"]) {
		t.Fatal("offline report bytes changed", err)
	}
	if !bytes.Contains(files["index.html"], []byte("原生 Act 晚到证明")) || !bytes.Contains(files["index.html"], []byte("crypto.subtle.digest")) {
		t.Fatal("offline supplement is not readable/verified")
	}
	assertNativeSupplementOfflineBrowser(t, files)
	if f.provider.queries != 1 || f.provider.dispatches != 0 {
		t.Fatal("unexpected ledger/replay calls", f.provider.queries, f.provider.dispatches)
	}
}
func TestNativeReconciliationCaptureGCHandoffAndExpiredManifest(t *testing.T) {
	f := newSupplementFixture(t)
	ctx := context.Background()
	proof := f.reconcile(t)
	id := proof.EvidenceRefs[0]
	var item contracts.EvidenceItem
	if _, err := f.o.Store.Get(ctx, "evidence", id, &item); err != nil {
		t.Fatal(err)
	}
	item.ExpiresAt = "2000-01-01T00:00:00Z"
	if err := f.o.Store.Put(ctx, "evidence", id, "w", item); err != nil {
		t.Fatal(err)
	}
	if err := f.o.Evidence.Collect(ctx, "w", time.Now()); err != nil {
		t.Fatal(err)
	}
	f.o.Store.Get(ctx, "evidence", id, &item)
	if item.Availability != "available" {
		t.Fatal("released hold lost active-run capture before report handoff", item)
	}
	f.seal(t)
	view, _ := f.report(t)
	lease, err := f.o.Evidence.OpenView(ctx, "w", "viewer", f.run.RunID, view)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.o.Evidence.Collect(ctx, "w", time.Now()); err != nil {
		t.Fatal(err)
	}
	f.o.Store.Get(ctx, "evidence", id, &item)
	if item.Availability != "available" {
		t.Fatal("view handoff lost capture", item)
	}
	if _, err := f.o.Evidence.RenewView(ctx, "w", "viewer", lease.LeaseID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.o.Evidence.Collect(ctx, "w", time.Now()); err != nil {
		t.Fatal(err)
	}
	f.reopen(t)
	view, supplement := f.report(t)
	if len(supplement.MissingEvidenceRefs) != 1 || supplement.MissingEvidenceRefs[0] != id || supplement.EvidenceManifest[0].Availability != "expired" || supplement.Inputs[0].Proof.Status != "resolved" {
		t.Fatal("expired evidence changed native fact", supplement)
	}
	files := supplementArchive(t, f, view)
	if bytes.Contains(files["report.json"], []byte(f.provider.result.After.Screenshot)) || bytes.Contains(files["native-reconciliation.json"], []byte(f.provider.result.After.Screenshot)) || bytes.Contains(files["index.html"], []byte(f.provider.result.After.Screenshot)) {
		t.Fatal("expired capture resurrected from private reconciliation ledger")
	}
	if _, exists := files["evidence/"+id]; exists {
		t.Fatal("expired capture exported")
	}
}
func TestNativeReconciliationReportRejectsForgedOriginalAndCrossScopeProof(t *testing.T) {
	for _, field := range []string{"ownerId", "holdId", "deviceId", "sessionId", "epoch", "payloadHash", "payload", "proof-action", "query-session"} {
		t.Run(field, func(t *testing.T) {
			f := newSupplementFixture(t)
			f.seal(t)
			f.reconcile(t)
			ctx := context.Background()
			var record map[string]any
			if _, err := f.o.Store.Get(ctx, "input_reconciliation", f.input.InputID, &record); err != nil {
				t.Fatal(err)
			}
			original, err := jsonObject(f.input)
			if err != nil {
				t.Fatal(err)
			}
			switch field {
			case "proof-action":
				record["proof"].(map[string]any)["actionId"] = "foreign"
			case "query-session":
				record["query"].(map[string]any)["result"].(map[string]any)["sessionId"] = "foreign"
			default:
				if field == "payload" {
					original[field] = map[string]any{"account": json.Number("9007199254740992")}
				} else {
					original[field] = "foreign"
				}
				raw, err := json.Marshal(original)
				if err != nil {
					t.Fatal(err)
				}
				var forged contracts.NativeInput
				if err := contracts.DecodeJSON(raw, &forged); err != nil {
					t.Fatal(err)
				}
				canonical, err := json.Marshal(forged)
				if err != nil {
					t.Fatal(err)
				}
				record["originalHash"] = digest.Hash(canonical)
			}
			if err := f.o.Store.Put(ctx, "input_reconciliation", f.input.InputID, "w", record); err != nil {
				t.Fatal(err)
			}
			if _, err := f.o.Report(ctx, "w", f.run.RunID); err == nil {
				t.Fatal("forged original/proof accepted", field)
			}
		})
	}
	t.Run("foreign-workspace", func(t *testing.T) {
		f := newSupplementFixture(t)
		f.seal(t)
		ctx := context.Background()
		if err := f.o.Store.Put(ctx, "input_reconciliation", f.input.InputID, "foreign", map[string]any{"proof": "must not decode"}); err != nil {
			t.Fatal(err)
		}
		view, err := f.o.Report(ctx, "w", f.run.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := view["nativeReconciliationSupplement"]; exists {
			t.Fatal("foreign proof leaked")
		}
		if _, err := f.o.Report(ctx, "foreign", f.run.RunID); err == nil {
			t.Fatal("foreign report accepted")
		}
	})
	t.Run("hash-tamper", func(t *testing.T) {
		f := newSupplementFixture(t)
		f.seal(t)
		f.reconcile(t)
		view, supplement := f.report(t)
		supplement.Inputs[0].PayloadHash = strings.Repeat("a", 64)
		view["nativeReconciliationSupplement"] = supplement
		if _, err := f.o.Evidence.ExportDownload(context.Background(), "w", f.run.RunID, "viewer", view); err == nil {
			t.Fatal("tampered supplement exported")
		}
	})
}

func assertNativeSupplementOfflineBrowser(t *testing.T, files map[string][]byte) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node unavailable; offline browser integration not verified")
	}
	chrome := ""
	for _, candidate := range []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "chromium", "chromium-browser", "google-chrome"} {
		if path, err := exec.LookPath(candidate); err == nil {
			chrome = path
			break
		}
	}
	if chrome == "" {
		t.Skip("Chromium unavailable; offline browser integration not verified")
	}
	directory := t.TempDir()
	for name, body := range files {
		path := filepath.Join(directory, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	page := (&url.URL{Scheme: "file", Path: filepath.Join(directory, "index.html")}).String()
	// Chromium's private pipe avoids ports and unrelated browser sessions. Wait
	// for the actual document load and DOM update, never a timing-based sleep.
	script := `const {spawn}=require('node:child_process');
const browser=spawn(process.argv[1],['--headless=new','--remote-debugging-pipe','--user-data-dir='+process.argv[3],'--no-first-run','--disable-sync','--disable-background-networking','--disable-default-apps','about:blank'],{stdio:['ignore','ignore','ignore','pipe','pipe']});
let sequence=0,buffer=Buffer.alloc(0);const pending=new Map(),listeners=new Map();
function call(method,params={},sessionId){return new Promise((resolve,reject)=>{const id=++sequence;pending.set(id,{resolve,reject});browser.stdio[3].write(JSON.stringify({id,method,params,...(sessionId?{sessionId}:{})})+'\0');});}
browser.stdio[4].on('data',chunk=>{buffer=Buffer.concat([buffer,chunk]);for(let end;(end=buffer.indexOf(0))>=0;){const raw=buffer.subarray(0,end);buffer=buffer.subarray(end+1);if(!raw.length)continue;const message=JSON.parse(raw.toString());if(message.id){const request=pending.get(message.id);if(request){pending.delete(message.id);message.error?request.reject(Error(JSON.stringify(message.error))):request.resolve(message.result);}}else{const key=message.sessionId+':'+message.method;const listener=listeners.get(key);if(listener&&listener(message.params)!==false)listeners.delete(key);}}});
browser.on('error',error=>{for(const request of pending.values())request.reject(error);});
const browserDone=new Promise(resolve=>browser.once('exit',()=>{for(const request of pending.values())request.reject(Error('isolated browser exited'));resolve();}));
for(const signal of ['SIGINT','SIGTERM'])process.on(signal,()=>browser.kill('SIGTERM'));
(async()=>{try{
 const target=await call('Target.createTarget',{url:'about:blank'});const {sessionId}=await call('Target.attachToTarget',{targetId:target.targetId,flatten:true});
 await call('Page.enable',{},sessionId);await call('Page.setLifecycleEventsEnabled',{enabled:true},sessionId);
 let loaderId,resolveLoad;const seenLoaders=new Set();const loaded=new Promise(resolve=>resolveLoad=resolve);
 const loadKey=sessionId+':Page.lifecycleEvent';listeners.set(loadKey,event=>{if(event.name==='load')seenLoaders.add(event.loaderId);if(loaderId&&seenLoaders.has(loaderId)){resolveLoad();return true;}return false;});
 const navigation=await call('Page.navigate',{url:process.argv[2]},sessionId);loaderId=navigation.loaderId;
 if(!loaderId)throw Error('offline document has no navigation loader');if(seenLoaders.has(loaderId)){listeners.delete(loadKey);resolveLoad();}await loaded;
 const result=await call('Runtime.evaluate',{awaitPromise:true,returnByValue:true,expression:
  '(async()=>{await new Promise((resolve,reject)=>{const check=()=>{const error=document.getElementById("error");if(!error.classList.contains("hidden")){observer.disconnect();reject(Error(error.textContent));return;}if(!document.getElementById("content").classList.contains("hidden")){observer.disconnect();resolve();}};const observer=new MutationObserver(check);observer.observe(document.body,{subtree:true,attributes:true,childList:true});check();});const section=document.getElementById("native-reconciliation");const preview=[...section.querySelectorAll("button")].find(button=>button.textContent==="预览截图");if(!preview)throw Error("no capture preview");preview.click();const image=section.querySelector("img");await image.decode();const original=document.getElementById("run-records");original.open=true;original.dispatchEvent(new Event("toggle"));return {supplementVisible:!section.classList.contains("hidden"),supplement:section.innerText,original:document.getElementById("run-record-body").innerText,overview:document.getElementById("overview").innerText,imageWidth:image.naturalWidth,error:document.getElementById("error").innerText};})()'},sessionId);
 if(result.exceptionDetails)throw Error(JSON.stringify(result.exceptionDetails));process.stdout.write(JSON.stringify(result.result.value));
 }finally{browser.kill('SIGTERM');await browserDone;}})().catch(error=>{process.stderr.write(String(error.stack||error));process.exitCode=1;});`
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, node, "-e", script, chrome, page, t.TempDir())
	command.Cancel = func() error { return command.Process.Signal(os.Interrupt) }
	command.WaitDelay = 5 * time.Second
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatal("real offline browser failed", string(output), err)
	}
	var rendered struct {
		SupplementVisible bool   `json:"supplementVisible"`
		Supplement        string `json:"supplement"`
		Original          string `json:"original"`
		Overview          string `json:"overview"`
		ImageWidth        int    `json:"imageWidth"`
		Error             string `json:"error"`
	}
	if err := json.Unmarshal(output, &rendered); err != nil {
		t.Fatal(string(output), err)
	}
	if !rendered.SupplementVisible || !strings.Contains(rendered.Supplement, "input_original") || !strings.Contains(rendered.Supplement, "applied") || !strings.Contains(rendered.Original, "interrupted") || !strings.Contains(rendered.Overview, "incomplete") || rendered.ImageWidth != 2 || rendered.Error != "" {
		t.Fatal("offline DOM lost original verdict or late proof/capture", rendered)
	}
}

func TestNativeReconciliationSupplementPreservesPendingLedgerStates(t *testing.T) {
	for _, state := range []string{"running", "unknown"} {
		t.Run(state, func(t *testing.T) {
			f := newSupplementFixture(t)
			f.seal(t)
			ctx := context.Background()
			original, err := json.Marshal(f.input)
			if err != nil {
				t.Fatal(err)
			}
			record := reportActReconciliation{OriginalHash: digest.Hash(original), Proof: contracts.InputReconciliation{InputID: f.input.InputID, DeviceID: f.input.DeviceID, ActionID: f.input.InputID, SessionID: f.input.SessionID, Status: state, CheckedAt: store.Now()}, Query: contracts.NativeActQueryResult{ActionID: f.input.InputID, Status: state}}
			if err := f.o.Store.Put(ctx, "input_reconciliation", f.input.InputID, "w", record); err != nil {
				t.Fatal(err)
			}
			_, supplement := f.report(t)
			if supplement.Inputs[0].Proof.Status != state || supplement.Inputs[0].Proof.Result != nil || len(supplement.EvidenceManifest) != 0 || len(supplement.MissingEvidenceRefs) != 0 || f.provider.queries != 0 || f.provider.dispatches != 0 {
				t.Fatal("report invented a terminal ledger fact", supplement)
			}
		})
	}
}

func TestNativeReconciliationRejectsCaptureBorrowedFromAnotherOriginalInput(t *testing.T) {
	f := newSupplementFixture(t)
	f.seal(t)
	proof := f.reconcile(t)
	ctx := context.Background()
	second := f.input
	second.InputID = "input_second"
	var payload map[string]any
	if err := contracts.DecodeJSON(f.sealed, &payload); err != nil {
		t.Fatal(err)
	}
	payload["nativeInputs"] = []contracts.NativeInput{f.input, second}
	payload["nativeInputOrigins"] = []NativeInputOrigin{{InputID: f.input.InputID, RunID: f.run.RunID, HoldID: f.input.HoldID, DeviceID: f.input.DeviceID, Purpose: "run"}, {InputID: second.InputID, RunID: f.run.RunID, HoldID: second.HoldID, DeviceID: second.DeviceID, Purpose: "run"}}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	payload["manifestHash"], payload["sealedPayloadBase64"] = digest.Hash(raw), base64.StdEncoding.EncodeToString(raw)
	if err := f.o.Store.Put(ctx, "report", f.run.RunID, "w", payload); err != nil {
		t.Fatal(err)
	}
	original, err := json.Marshal(second)
	if err != nil {
		t.Fatal(err)
	}
	proof.InputID, proof.ActionID = second.InputID, second.InputID
	result := *proof.Result
	result.ActionID = second.InputID
	proof.Result = &result
	record := reportActReconciliation{Proof: proof, OriginalHash: digest.Hash(original), Query: contracts.NativeActQueryResult{ActionID: second.InputID, Status: "finished", Result: result}}
	capture := reportActEvidence{InputID: second.InputID, HoldID: second.HoldID, DeviceID: second.DeviceID, SessionID: second.SessionID, EvidenceRefs: proof.EvidenceRefs}
	if err := f.o.Store.Batch(ctx, []store.Doc{{Kind: "input_reconciliation", ID: second.InputID, Workspace: "w", Value: record}, {Kind: "input_act_evidence", ID: second.InputID, Workspace: "w", Value: capture}}, "test.borrowed_capture", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.o.Report(ctx, "w", f.run.RunID); err == nil || err.Error() != "NATIVE_RECONCILIATION_EVIDENCE_SCOPE_MISMATCH" {
		t.Fatal("deduplication hid cross-input evidence", err)
	}
}

func TestPublicNativeReconciliationProofKeepsFactsWithoutRetainingCaptureBodies(t *testing.T) {
	proof := contracts.InputReconciliation{InputID: "input", Status: "resolved", EvidenceRefs: []string{"ev_capture"}, Result: &contracts.NativeActResult{ActionID: "input", SessionID: "session", Effect: "applied", Timing: contracts.NativeActTiming{Act: 42}, After: contracts.NativeActAfter{Screenshot: "private-capture-body", TreeDiff: []contracts.NativeActDiffEntry{{Change: "added"}}, CaptureSeq: "capture", AppContext: "dev.fixture", TreeDiffTruncated: true}}}
	public := publicActReconciliationProof(proof)
	if public.Result.After.Screenshot != "" || len(public.Result.After.TreeDiff) != 0 || public.Result.After.CaptureSeq != "capture" || public.Result.After.AppContext != "dev.fixture" || public.Result.After.TreeDiffTruncated || public.Result.Effect != "applied" || public.Result.Timing.Act != 42 || len(public.EvidenceRefs) != 1 {
		t.Fatal("public proof lost facts or retained capture body", public)
	}
	if proof.Result.After.Screenshot != "private-capture-body" || len(proof.Result.After.TreeDiff) != 1 || proof.Result == public.Result {
		t.Fatal("projection mutated private ledger", proof)
	}
}

func TestNativeReconciliationTruncatedDiffProjectionValidatesAndExportsOnlyEvidence(t *testing.T) {
	f := newSupplementFixture(t)
	ctx := context.Background()
	f.input.Payload.(map[string]any)["capture"] = "afterTreeDiff"
	if err := f.o.Store.Put(ctx, "input", f.input.InputID, "w", f.input); err != nil {
		t.Fatal(err)
	}
	f.provider.result.After.Screenshot = ""
	f.provider.result.After.TreeDiff = []contracts.NativeActDiffEntry{{Change: "changed", NodeRef: "node-original", Text: "private full tree difference"}}
	f.provider.result.After.TreeDiffTruncated = true
	f.seal(t)
	proof := f.reconcile(t)
	view, supplement := f.report(t)
	if err := contracts.Validate("NativeReconciliationSupplement", supplement); err != nil {
		t.Fatal("metadata projection violates public contract", err)
	}
	after := supplement.Inputs[0].Proof.Result.After
	if after.Screenshot != "" || len(after.TreeDiff) != 0 || after.TreeDiffTruncated || after.CaptureSeq != f.provider.result.After.CaptureSeq || after.AppContext != f.provider.result.After.AppContext || !supplement.EvidenceManifest[0].Truncated {
		t.Fatal("public projection dropped capture metadata or retained raw diff", supplement)
	}
	var retained reportActReconciliation
	if _, err := f.o.Store.Get(ctx, "input_reconciliation", f.input.InputID, &retained); err != nil || retained.Query.Result.After.TreeDiffTruncated || len(retained.Query.Result.After.TreeDiff) != 0 || retained.Query.Result.After.Screenshot != "" || retained.OriginalHash == "" {
		t.Fatal("private record retained quota-bypassing capture bodies or lost original hash", retained, err)
	}
	files := supplementArchive(t, f, view)
	if bytes.Contains(files["report.json"], []byte("private full tree difference")) || bytes.Contains(files["native-reconciliation.json"], []byte("private full tree difference")) || !bytes.Contains(files["evidence/"+proof.EvidenceRefs[0]], []byte("private full tree difference")) {
		t.Fatal("raw diff escaped quota-controlled evidence")
	}
}

func TestNativeReconciliationRequiresOriginalFrozenRunAndOriginScope(t *testing.T) {
	for _, field := range []string{"run-workspace", "run-device", "scope-run", "origin-run"} {
		t.Run(field, func(t *testing.T) {
			f := newSupplementFixture(t)
			f.seal(t)
			ctx := context.Background()
			var payload map[string]any
			if err := contracts.DecodeJSON(f.sealed, &payload); err != nil {
				t.Fatal(err)
			}
			switch field {
			case "run-workspace":
				payload["run"].(map[string]any)["workspaceId"] = "foreign"
			case "run-device":
				payload["run"].(map[string]any)["deviceIds"] = []string{"foreign"}
			case "scope-run":
				payload["nativeScope"].(map[string]any)["runId"] = "foreign"
			case "origin-run":
				payload["nativeInputOrigins"].([]any)[0].(map[string]any)["runId"] = "foreign"
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			payload["manifestHash"], payload["sealedPayloadBase64"] = digest.Hash(raw), base64.StdEncoding.EncodeToString(raw)
			if err := f.o.Store.Put(ctx, "report", f.run.RunID, "w", payload); err != nil {
				t.Fatal(err)
			}
			if _, err := f.o.Report(ctx, "w", f.run.RunID); err == nil || err.Error() != "NATIVE_RECONCILIATION_ORIGINAL_SCOPE_MISMATCH" {
				t.Fatal("foreign frozen original scope accepted", field, err)
			}
		})
	}
}

func TestNativeReconciliationSupplementContractRejectsPrivateCaptureFields(t *testing.T) {
	f := newSupplementFixture(t)
	f.seal(t)
	f.reconcile(t)
	_, supplement := f.report(t)
	for _, field := range []string{"screenshot", "treeDiff", "treeDiffTruncated"} {
		t.Run(field, func(t *testing.T) {
			object, err := jsonObject(supplement)
			if err != nil {
				t.Fatal(err)
			}
			after := object["inputs"].([]any)[0].(map[string]any)["proof"].(map[string]any)["result"].(map[string]any)["after"].(map[string]any)
			switch field {
			case "screenshot":
				after[field] = "raw"
			case "treeDiff":
				after[field] = []any{}
			case "treeDiffTruncated":
				after[field] = false
			}
			if err := contracts.Validate("NativeReconciliationSupplement", object); err == nil {
				t.Fatal("public metadata contract accepted private capture field", field)
			}
		})
	}
}

func TestNativeReconciliationDoesNotInventProofForUnverifiablePrivateRecord(t *testing.T) {
	f := newSupplementFixture(t)
	f.seal(t)
	ctx := context.Background()
	old := map[string]any{"original": f.input, "proof": contracts.InputReconciliation{InputID: f.input.InputID, DeviceID: f.input.DeviceID, SessionID: f.input.SessionID, ActionID: f.input.InputID, Status: "unknown", CheckedAt: store.Now()}, "query": contracts.NativeActQueryResult{ActionID: f.input.InputID, Status: "unknown"}}
	if err := f.o.Store.Put(ctx, "input_reconciliation", f.input.InputID, "w", old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.o.Report(ctx, "w", f.run.RunID); err == nil || err.Error() != "NATIVE_RECONCILIATION_ORIGINAL_UNVERIFIABLE" {
		t.Fatal("missing original hash gained a compatibility proof", err)
	}
	var original contracts.NativeInput
	if _, err := f.o.Store.Get(ctx, "input", f.input.InputID, &original); err != nil || !sameReportJSON(original, f.input) {
		t.Fatal("unverifiable record rewrote original Unknown", original, err)
	}
}

func (f *supplementFixture) assertPrivateLedgerMetadata(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	rows, err := f.o.Store.DB.QueryContext(ctx, "SELECT kind,body FROM docs WHERE workspace='w' AND kind IN ('input','input_reconciliation','native_operation') UNION ALL SELECT kind,body FROM events WHERE workspace='w' AND kind='input.reconciled'")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var raw []byte
		if err := rows.Scan(&kind, &raw); err != nil {
			t.Fatal(err)
		}
		screenshot := f.provider.result.After.Screenshot
		if screenshot != "" && bytes.Contains(raw, []byte(screenshot)) {
			t.Fatal("SQL metadata/event retained unmetered screenshot", kind)
		}
		if bytes.Contains(raw, []byte("private full tree difference")) {
			t.Fatal("SQL metadata/event retained unmetered tree diff", kind)
		}
		if kind == "input_reconciliation" {
			var record map[string]any
			if err := contracts.DecodeJSON(raw, &record); err != nil {
				t.Fatal(err)
			}
			if _, exists := record["original"]; exists {
				t.Fatal("private record duplicated original input")
			}
			canonical, err := json.Marshal(f.input)
			if err != nil || record["originalHash"] != digest.Hash(canonical) {
				t.Fatal("private original hash does not bind exact input", record, err)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
