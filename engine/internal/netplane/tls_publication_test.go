package netplane

import (
	"context"
	"testing"
)

func TestTLSReceiptFailureSealsBindingBeforeServingRequests(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(map[bool]string{false: "http1", true: "http2"}[h2], func(t *testing.T) {
			n := setupNet(t)
			session := openMock(t, n, "unpublished")
			if _, err := n.DB.DB.ExecContext(t.Context(), `CREATE TRIGGER reject_tls_receipt BEFORE INSERT ON events WHEN NEW.kind='network.tls_completed' BEGIN SELECT RAISE(ABORT,'injected TLS receipt failure'); END`); err != nil {
				t.Fatal(err)
			}
			client := tunnelClient(t, n, session, h2)
			response, err := client.Get("https://mock.invalid/home")
			if response != nil {
				response.Body.Close()
			}
			if err == nil {
				t.Fatal("a TLS request ran without its durable connection receipt")
			}
			n.mu.Lock()
			binding := n.listeners[session.SessionID].current
			n.mu.Unlock()
			if binding.ctx.Err() == nil {
				t.Fatal("TLS publication failure left the binding open")
			}
			flows, err := n.BindingFlows(context.Background(), "w", session.BindingID)
			if err != nil || len(flows) != 0 {
				t.Fatal("failed TLS publication admitted an application request", flows, err)
			}
		})
	}
}
