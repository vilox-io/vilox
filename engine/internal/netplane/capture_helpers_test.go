package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func savedFlow(t *testing.T, n *Netplane, workspace string) contracts.Flow {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		rows, err := n.DB.List(context.Background(), "flow", workspace)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			var flow contracts.Flow
			if err = json.Unmarshal(row, &flow); err != nil {
				t.Fatal(err)
			}
			if flow.Lifecycle != "open" {
				return flow
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("proxy did not persist its terminal capture")
		}
		time.Sleep(time.Millisecond * 10)
	}
}
func proxyClient(t *testing.T, session Session) *http.Client {
	t.Helper()
	u, err := url.Parse("http://" + session.Address)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}, Timeout: 5 * time.Second}
}
