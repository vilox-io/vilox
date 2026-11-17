// vilox-maintenance performs an explicit, offline, local-only history reset.
// It has no RPC client, recovery runner, or device connection.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/runtimecontrol"
	"dev.vilox/engine/internal/store"
)

// Reuse the owning provider's read-only host identity reader. A reused PID is
// not the original producer, and a phone/simulator App PID is not a host tool.
func probeIdentity(value map[string]any) (bool, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return false, err
	}
	var expected providers.RuntimeProcessIdentity
	if err = json.Unmarshal(raw, &expected); err != nil {
		return false, err
	}
	if expected.PID < 2 || expected.Seconds == 0 || expected.Executable == "" {
		// Empty placeholders and partial identities do not identify a process.
		return false, nil
	}
	actual, alive, err := providers.ReadRuntimeProcess(expected.PID)
	return alive && actual == expected, err
}

type plan struct {
	Operation              string                   `json:"operation"`
	RuntimeRoot            string                   `json:"runtimeRoot"`
	StoppedInstance        runtimecontrol.Instance  `json:"stoppedInstance"`
	InstanceSHA256         string                   `json:"instanceSha256"`
	Inventory              store.OfflineCleanupPlan `json:"inventory"`
	RuntimeLog             *store.OfflineFile       `json:"runtimeLog,omitempty"`
	UnknownOutcomeBoundary string                   `json:"unknownOutcomeBoundary"`
}

func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func writeNew(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, w := f.Write(append(raw, '\n'))
	s := f.Sync()
	c := f.Close()
	if err = errors.Join(w, s, c); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
func canonical(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("absolute paths required")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if real != filepath.Clean(path) {
		return "", errors.New("symlinked roots forbidden")
	}
	return real, nil
}
func outside(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && (rel == ".." || len(rel) > 3 && rel[:3] == "../")
}
func run() error {
	state := flag.String("state", "", "existing Engine state root")
	runtime := flag.String("runtime", "", "existing managed runtime root")
	planPath := flag.String("plan", "", "new plan receipt path; plan only")
	applyPath := flag.String("apply", "", "existing reviewed plan path; execute exact plan")
	receipt := flag.String("receipt", "", "new result receipt path, required for apply")
	discardSource := flag.Bool("discard-network-binding-source", false, "discard exactly one reviewed invalid source association; preserve all other state")
	resetIOSAgent := flag.Bool("reset-ios-agent-admission", false, "revoke one reviewed packet-capture admission after recorded Agent/Runner uninstalls; preserve all closure obligations")
	resetDevice := flag.String("device", "", "exact iOS Agent admission owner device ID")
	resetAgentOperation := flag.String("agent-uninstall-operation", "", "exact settled Agent uninstall operation ID")
	resetRunnerOperation := flag.String("runner-uninstall-operation", "", "exact settled Runner uninstall operation ID")
	discardWorkspace := flag.String("workspace", "", "exact admission-reset/source-discard workspace ID")
	discardID := flag.String("document-id", "", "exact network_binding_source document ID")
	discardRevision := flag.Int64("revision", 0, "exact admission-reset/source-discard storage revision")
	discardSHA256 := flag.String("body-sha256", "", "exact admission-reset/source-discard body SHA-256")
	flag.Parse()
	if flag.NArg() != 0 || (*planPath == "") == (*applyPath == "") {
		return errors.New("choose --plan or --apply, with --state and --runtime; apply also requires --receipt")
	}
	discardTarget := store.OfflineTransportDiscardTarget{WorkspaceID: *discardWorkspace, DocumentID: *discardID, Revision: *discardRevision, BodySHA256: *discardSHA256}
	if *discardSource && *resetIOSAgent {
		return errors.New("choose exactly one maintenance operation")
	}
	if !*discardSource && !*resetIOSAgent && (*discardWorkspace != "" || *discardID != "" || *discardRevision != 0 || *discardSHA256 != "") {
		return errors.New("target flags require --discard-network-binding-source or --reset-ios-agent-admission")
	}
	if *discardSource && (*discardWorkspace == "" || *discardID == "" || *discardRevision < 1 || *discardSHA256 == "") {
		return errors.New("source discard requires exact --workspace, --document-id, --revision and --body-sha256")
	}
	if !*resetIOSAgent && (*resetDevice != "" || *resetAgentOperation != "" || *resetRunnerOperation != "") {
		return errors.New("Agent reset target flags require --reset-ios-agent-admission")
	}
	if *resetIOSAgent && (*resetDevice == "" || *discardWorkspace == "" || *discardRevision < 1 || *discardSHA256 == "" || *resetAgentOperation == "" || *resetRunnerOperation == "" || *discardID != "") {
		return errors.New("Agent reset requires exact --device, --workspace, --revision, --body-sha256, --agent-uninstall-operation and --runner-uninstall-operation; no --document-id")
	}
	root, err := canonical(*state)
	if err != nil {
		return err
	}
	runtimeRoot, err := canonical(*runtime)
	if err != nil {
		return err
	}
	if !outside(root, runtimeRoot) || !outside(runtimeRoot, root) {
		return errors.New("state/runtime roots must be disjoint")
	}
	for _, path := range []string{*planPath, *applyPath, *receipt} {
		if path != "" && (!filepath.IsAbs(path) || !outside(path, root) || !outside(path, runtimeRoot)) {
			return errors.New("plan/result receipts must be absolute and outside state/runtime roots")
		}
	}
	if *applyPath != "" && *receipt == "" {
		return errors.New("--receipt required")
	}
	if *receipt != "" {
		if _, err = os.Lstat(*receipt); !os.IsNotExist(err) {
			return errors.New("result receipt must not exist")
		}
	}
	ctx := context.Background()
	paths := runtimecontrol.Paths{Root: runtimeRoot}
	bootstrap, err := paths.Lock(ctx, "bootstrap", false)
	if err != nil {
		return err
	}
	defer bootstrap.Close()
	engine, err := paths.Lock(ctx, "engine", false)
	if err != nil {
		return err
	}
	defer engine.Close()
	host, err := store.Singleton(root)
	if err != nil {
		return err
	}
	defer host.Close()
	var stopped runtimecontrol.Instance
	if err = paths.Read("instance", &stopped); err != nil {
		return err
	}
	if stopped.Phase != "stopped" || stopped.ShutdownID == "" || stopped.StateRoot != root {
		return errors.New("formal normal stop receipt for this state root required")
	}
	instanceRaw, err := os.ReadFile(filepath.Join(runtimeRoot, "instance.json"))
	if err != nil {
		return err
	}
	if *discardSource {
		return runTransportDiscard(ctx, root, runtimeRoot, stopped, instanceRaw, discardTarget, *planPath, *applyPath, *receipt)
	}
	if *resetIOSAgent {
		target := store.OfflineIOSAgentResetTarget{DeviceID: *resetDevice, WorkspaceID: *discardWorkspace, Revision: *discardRevision, BodySHA256: *discardSHA256, AgentOperationID: *resetAgentOperation, RunnerOperationID: *resetRunnerOperation}
		return runIOSAgentReset(ctx, root, runtimeRoot, stopped, instanceRaw, target, *planPath, *applyPath, *receipt)
	}
	inventory, err := store.OfflineCleanupInventory(ctx, root, probeIdentity)
	if err != nil {
		return err
	}
	if inventory.StoreID != stopped.StoreID {
		return errors.New("stopped instance store identity mismatch")
	}
	p := plan{store.OfflineResetScope, runtimeRoot, stopped, digest(instanceRaw), inventory, nil, "User explicitly discards old local unknown/pending records. Original external effects remain unknown. This is not recovery, release, or successful closure; future use requires fresh preparation."}
	logPath := filepath.Join(runtimeRoot, "engine.log")
	if info, e := os.Lstat(logPath); e == nil {
		if !info.Mode().IsRegular() {
			return errors.New("runtime log must be regular")
		}
		file, e := store.OfflineFileSnapshot(logPath)
		if e != nil {
			return e
		}
		p.RuntimeLog = &file
	} else if !os.IsNotExist(e) {
		return e
	}
	if *planPath != "" {
		if err = writeNew(*planPath, p); err != nil {
			return err
		}
		fmt.Printf("plan written; kept=%d deleted=%d unresolved-discard=%d stopped-pending=%d blockers=%d\n", len(inventory.Keep), len(inventory.Delete), len(inventory.DiscardedUnresolved), len(stopped.PendingResources), len(inventory.Blockers))
		return nil
	}
	raw, err := os.ReadFile(*applyPath)
	if err != nil {
		return err
	}
	var approved plan
	if err = json.Unmarshal(raw, &approved); err != nil {
		return err
	}
	a, _ := json.Marshal(p)
	b, _ := json.Marshal(approved)
	if string(a) != string(b) {
		return errors.New("reviewed plan no longer matches current stopped state")
	}
	if len(inventory.Blockers) != 0 {
		return errors.New("plan has blockers; no cleanup performed")
	}
	// Durable intent exists before the first deletion; the reviewed plan is never
	// overwritten. On any error, preserve this receipt and stop without replay.
	if err = writeNew(*receipt, map[string]any{"state": "started", "planSha256": digest(raw), "scope": p.Operation, "unknownOutcomeBoundary": p.UnknownOutcomeBoundary}); err != nil {
		return err
	}
	if err = store.ApplyOfflineCleanup(ctx, inventory, probeIdentity); err != nil {
		return err
	}
	if p.RuntimeLog != nil {
		logFile, e := store.OfflineFileSnapshot(logPath)
		if e != nil {
			return e
		}
		if logFile.SHA256 != p.RuntimeLog.SHA256 {
			return errors.New("runtime log changed")
		}
		if err = os.Remove(logPath); err != nil {
			return err
		}
	}
	// Remove the obsolete inventory projection, without inventing closed facts.
	stopped.PendingResources = nil
	stopped.PendingResourcesTruncated = false
	if err = paths.Write("instance", stopped); err != nil {
		return err
	}
	after, err := store.OfflineCleanupInventory(ctx, root, probeIdentity)
	if err != nil {
		return err
	}
	beforeAssets, _ := json.Marshal(inventory.Keep)
	afterAssets, _ := json.Marshal(after.Keep)
	beforeFiles, _ := json.Marshal(inventory.FilesKept)
	afterFiles, _ := json.Marshal(after.FilesKept)
	if string(beforeAssets) != string(afterAssets) || string(beforeFiles) != string(afterFiles) || len(after.Delete) != 0 {
		return errors.New("post-cleanup asset/history verification failed")
	}
	return writeNew(*receipt+".completed.json", map[string]any{"state": "completed", "planSha256": digest(raw), "scope": p.Operation, "assetsSha256Before": digest(beforeAssets), "assetsSha256After": digest(afterAssets), "assetFilesSha256Before": digest(beforeFiles), "assetFilesSha256After": digest(afterFiles), "kept": after.Keep, "remainingHistoryDocuments": len(after.Delete), "discardedUnresolved": inventory.DiscardedUnresolved, "discardedStoppedPending": p.StoppedInstance.PendingResources, "unknownOutcomeBoundary": p.UnknownOutcomeBoundary})
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "maintenance:", err)
		os.Exit(1)
	}
}
