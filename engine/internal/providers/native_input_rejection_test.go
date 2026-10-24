package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func rejectionCommand() contracts.NativeCommand {
	return contracts.NativeCommand{ProtocolVersion: contracts.ProtocolVersion, InputID: "new-input", PayloadHash: strings.Repeat("a", 64), ControllerBinding: "binding", Epoch: "1", ProviderInstance: "provider", JournalInstanceID: "journal", Operation: "tap"}
}

func rejectionBody(command contracts.NativeCommand) map[string]any {
	return map[string]any{"code": "NATIVE_INPUT_NOT_ADMITTED", "method": "input", "inputId": command.InputID, "payloadHash": command.PayloadHash, "controllerBinding": command.ControllerBinding, "epoch": command.Epoch, "providerInstance": command.ProviderInstance, "journalInstanceId": command.JournalInstanceID, "operation": command.Operation}
}

func TestPinnedInputTransportRequiresExactExplicitPreAdmissionRefusal(t *testing.T) {
	for _, mutation := range []string{"", "status", "code", "method", "inputId", "payloadHash", "controllerBinding", "epoch", "providerInstance", "journalInstanceId", "operation", "unknown", "malformed"} {
		t.Run(mutation, func(t *testing.T) {
			command := rejectionCommand()
			body := rejectionBody(command)
			status := http.StatusBadRequest
			if mutation == "status" {
				status = http.StatusInternalServerError
			} else if mutation == "unknown" {
				body["outcome"] = "rejected_before_effect"
			} else if mutation != "" && mutation != "malformed" {
				body[mutation] = "different"
			}
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				if mutation == "malformed" {
					_, _ = w.Write([]byte("{?"))
				} else {
					_ = json.NewEncoder(w).Encode(body)
				}
			}))
			defer server.Close()
			agent, err := NewAgent(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close(context.Background())
			var receipt contracts.Receipt
			err = agent.Call(context.Background(), "input", command, &receipt)
			var rejection *NativeInputRejectedError
			if mutation == "" {
				if !errors.As(err, &rejection) || !rejection.Matches(command) {
					t.Fatal("explicit refusal was lost", err)
				}
			} else if err == nil || errors.As(err, &rejection) {
				t.Fatal("unproven HTTP failure promised no admission", err)
			}
			if calls != 1 || receipt.InputID != "" || receipt.Source != "" {
				t.Fatal("transport retried or fabricated a receipt", calls, receipt)
			}
		})
	}
}
