package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"syscall"
	"time"
)

func fail(code string) {
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"protocol": 1, "error": code})
	// No absolute container path, raw data or private input in diagnostics.
	os.Exit(1)
}
func main() {
	timer := time.AfterFunc(10*time.Second, func() { os.Exit(124) })
	defer timer.Stop()
	ownerPattern := regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
	if len(os.Args) == 9 && (os.Args[1] == "--revoke-gate" || os.Args[1] == "--drain-gate") && os.Args[3] == "--gate-id" && os.Args[5] == "--gate-token" && os.Args[7] == "--owner" && ownerPattern.MatchString(os.Args[8]) {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"protocol": 1, "owner": os.Args[8], "pid": os.Getpid(), "uid": os.Getuid()})
		operation, state := gateRevoke, "revoked"
		if os.Args[1] == "--drain-gate" {
			operation, state = gateDrain, "drained"
		}
		gate, err := lockGate(os.Args[2], os.Args[4], os.Args[6], operation)
		if err != nil {
			fail("GATE_UNAVAILABLE")
		}
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"protocol": 1, "gateIdentity": os.Args[4], "gateToken": os.Args[6], "state": state}) != nil {
			os.Exit(1)
		}
		runtime.KeepAlive(gate)
		os.Exit(0)
	}
	if (len(os.Args) != 9 && len(os.Args) != 15 && len(os.Args) != 19) || os.Args[7] != "--root-id" || os.Args[5] != "--request-b64" || os.Args[1] != "--root" || os.Args[3] != "--owner" || !ownerPattern.MatchString(os.Args[4]) {
		fail("INVALID_INVOCATION")
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"protocol": 1, "owner": os.Args[4], "pid": os.Getpid(), "uid": os.Getuid()})
	if len(os.Args[6]) > 87384 {
		fail("INVALID_REQUEST")
	}
	data, decodeErr := base64.StdEncoding.Strict().DecodeString(os.Args[6])
	if len(os.Args[6]) > 87384 || decodeErr != nil || len(data) > 65536 || base64.StdEncoding.EncodeToString(data) != os.Args[6] {
		fail("INVALID_REQUEST")
	}
	input, requestErr := decodeRequest(data)
	if requestErr != nil {
		fail("INVALID_REQUEST")
	}
	if err := input.validate(); err != nil {
		fail("INVALID_REQUEST")
	}
	timer.Reset(time.Duration(input.TimeoutMs) * time.Millisecond)
	var gate *os.File
	if len(os.Args) >= 15 {
		if os.Args[9] != "--gate" || os.Args[11] != "--gate-id" || os.Args[13] != "--gate-token" {
			fail("INVALID_INVOCATION")
		}
		var err error
		operation := gateRead
		if input.isMutation() {
			operation = gateMutation
		}
		gate, err = lockGate(os.Args[10], os.Args[12], os.Args[14], operation)
		if errors.Is(err, errGateRevoked) {
			fail("GATE_REVOKED")
		}
		if err != nil {
			fail("GATE_UNAVAILABLE")
		}
	}
	root, err := os.OpenRoot(os.Args[2])
	if err != nil {
		fail("CONTAINER_UNAVAILABLE")
	}
	defer root.Close()
	directory, err := root.OpenFile(".", os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		fail("CONTAINER_UNAVAILABLE")
	}
	info, err := directory.Stat()
	_ = directory.Close()
	if err != nil {
		fail("CONTAINER_UNAVAILABLE")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || fmt.Sprintf("%d:%d:%d", stat.Uid, stat.Dev, stat.Ino) != os.Args[8] {
		fail("CONTAINER_CHANGED")
	}
	var protection *toolProtection
	if len(os.Args) == 19 {
		if os.Args[15] != "--protected-path" || os.Args[17] != "--protected-id" || (input.Operation != "mkdir" && input.Operation != "remove" && input.Operation != "push" && input.Operation != "push-stream" && input.Operation != "push-cleanup") {
			fail("INVALID_INVOCATION")
		}
		protection, err = admitProtection(root, os.Args[16], os.Args[18])
		if err != nil {
			fail("PROTECTION_UNAVAILABLE")
		}
		defer protection.directory.Close()
		if err := protection.admit(root, input); err != nil {
			if errors.Is(err, errProtectedTool) {
				fail("PROTECTED_TOOL_PATH")
			}
			fail("PROTECTION_UNAVAILABLE")
		}
	}
	if input.Operation == "push-cleanup" {
		plan, err := preparePushCleanup(root, input)
		if err != nil {
			fail("PUSH_ADMISSION_REJECTED")
		}
		defer plan.plan.close()
		plan.plan.protection = protection
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"protocol": 1, "operation": "push-cleanup", "path": input.Path, "dispatched": true}) != nil {
			os.Exit(1)
		}
		if cleanupPush(plan) != nil {
			fail("MUTATION_OUTCOME_UNKNOWN")
		}
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"protocol": 1, "operation": "push-cleanup", "path": input.Path, "transferId": input.TransferID, "parentIdentity": input.ParentID, "cleaned": true}) != nil {
			os.Exit(1)
		}
		runtime.KeepAlive(gate)
		os.Exit(0)
	}
	if input.Operation == "push" || input.Operation == "push-stream" {
		plan, err := preparePush(root, input)
		if err != nil {
			fail("PUSH_ADMISSION_REJECTED")
		}
		defer plan.close()
		if input.Operation == "push-stream" {
			plan.stream = os.Stdin
		}
		plan.protection, plan.root = protection, root
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"protocol": 1, "operation": input.Operation, "path": input.Path, "dispatched": true}) != nil {
			os.Exit(1)
		}
		var networkInput io.ReadWriteCloser
		if input.Operation == "push-stream" && input.InputPort != 0 {
			var err error
			networkInput, err = openPushInput(input.InputPort, time.Duration(input.TimeoutMs)*time.Millisecond)
			if err != nil {
				fail("MUTATION_OUTCOME_UNKNOWN")
			}
			if err = json.NewEncoder(networkInput).Encode(map[string]any{"protocol": 1, "operation": "push-stream", "owner": os.Args[4], "pid": os.Getpid(), "uid": os.Getuid(), "transferId": input.TransferID, "sourceId": input.SourceID, "parentIdentity": plan.parentIdentity, "rootIdentity": plan.rootIdentity}); err != nil {
				networkInput.Close()
				fail("MUTATION_OUTCOME_UNKNOWN")
			}
			plan.stream = networkInput
		}
		err = push(plan, input, os.Stdout)
		if networkInput != nil {
			networkInput.Close()
		}
		if err != nil {
			failure := map[string]any{"protocol": 1, "error": "MUTATION_OUTCOME_UNKNOWN"}
			if plan.phase != "" {
				failure["phase"] = plan.phase
			}
			var errno syscall.Errno
			if errors.As(err, &errno) {
				failure["errno"] = int(errno)
			}
			_ = json.NewEncoder(os.Stdout).Encode(failure)
			os.Exit(1)
		}
		runtime.KeepAlive(gate)
		os.Exit(0)
	}
	if input.isMutation() {
		// This frame marks the change boundary, not a claim that a change
		// occurred. Missing completion after it must never be replayed as safe.
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"protocol": 1, "operation": input.Operation, "path": input.Path, "dispatched": true}) != nil {
			os.Exit(1)
		}
		var value mutationResult
		var mutationErr error
		if protection != nil {
			value, mutationErr = mutateProtected(root, input, protection)
		} else {
			value, mutationErr = mutate(root, input)
		}
		if mutationErr != nil {
			fail("MUTATION_OUTCOME_UNKNOWN")
		}
		if json.NewEncoder(os.Stdout).Encode(value) != nil {
			os.Exit(1)
		}
		runtime.KeepAlive(gate)
		os.Exit(0)
	}
	if input.Operation == "pull" {
		if err := pull(root, input, os.Stdout); err != nil {
			fail("FILE_TRANSFER_INCOMPLETE")
		}
		runtime.KeepAlive(gate)
		os.Exit(0)
	}
	result, err := query(root, input)
	if err != nil {
		fail("PATH_OR_FILE_UNAVAILABLE")
	}
	if json.NewEncoder(os.Stdout).Encode(result) != nil {
		os.Exit(1)
	}
	// A gated native reader keeps its advisory lock until kernel process exit,
	// including deadline/error exits. A revoke receipt is its drain boundary.
	runtime.KeepAlive(gate)
	os.Exit(0)
}
