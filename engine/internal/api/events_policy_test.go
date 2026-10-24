package api

import (
	"bufio"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEventStreamRechecksLiveMCPPolicyAndRejectsBootstrap(t *testing.T) {
	for _, kind := range []string{"mcp", "program"} {
		t.Run(kind, func(t *testing.T) { testEventStreamPolicy(t, kind) })
	}
}

func testEventStreamPolicy(t *testing.T, kind string) {
	s, _ := testAPI(t)
	ctx := context.Background()
	var err error
	s.Evidence, err = evidence.New(s.Store)
	if err != nil {
		t.Fatal(err)
	}
	w := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{kind: map[string]any{"view": true}}, Evidence: map[string]any{}}
	if err = s.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	bootstrap, err := s.Auth.Client(ctx, "mcp-events-bootstrap", "mcp-bootstrap", []string{"bootstrap.mcp", "view"})
	if err != nil {
		t.Fatal(err)
	}
	principal, _ := s.Auth.Authenticate(ctx, "Bearer "+bootstrap)
	credential, err := s.Auth.DelegateMCP(ctx, principal, "w")
	if kind == "program" {
		parent, parentErr := s.Auth.Operator(ctx)
		if parentErr != nil {
			t.Fatal(parentErr)
		}
		credential, err = s.Auth.DelegateProgram(ctx, parent, "w", nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(s.events))
	defer server.Close()
	denied, _ := http.NewRequest("GET", server.URL+"?workspace=w", nil)
	denied.Header.Set("Authorization", "Bearer "+bootstrap)
	response, err := http.DefaultClient.Do(denied)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 403 {
		t.Fatal("bootstrap bypassed explicit project selection through events", response.StatusCode)
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(cctx, "GET", server.URL+"?workspace=w", nil)
	request.Header.Set("Authorization", "Bearer "+credential["token"].(string))
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, ": keepalive") {
			break
		}
	}
	w.Policy[kind] = map[string]any{"view": false}
	if err = s.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	if err = s.Store.Append(ctx, "w", "private.after_revoke", "test", map[string]any{"value": "must-never-be-streamed"}); err != nil {
		t.Fatal(err)
	}
	rest := ""
	for {
		line, err := reader.ReadString('\n')
		rest += line
		if err != nil {
			break
		}
	}
	if strings.Contains(rest, "must-never-be-streamed") || cctx.Err() != nil {
		t.Fatal("revoked event stream continued delivering or stayed open", rest, cctx.Err())
	}
}
