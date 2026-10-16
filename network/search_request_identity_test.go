package network

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchRequestIdentityUsesTypedPagination(t *testing.T) {
	// The selected SearchAll fields retain their upstream numbers and types:
	// keyword=1, pagination=10; Pagination.page_size=int32/1, next=string/2.
	file := filepath.Join(t.TempDir(), "search.proto")
	source := `syntax="proto3";package bilibili.polymer.app.search.v1;message Pagination{int32 page_size=1;string next=2;}message SearchAllRequest{string keyword=1;Pagination pagination=10;}message SearchAllResponse{}service Search{rpc SearchAll(SearchAllRequest)returns(SearchAllResponse);}`
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	registry, err := LoadSchema(file)
	if err != nil {
		t.Fatal(err)
	}
	method := "/bilibili.polymer.app.search.v1.Search/SearchAll"
	fields := map[string]json.RawMessage{"/keyword": json.RawMessage(`"Vilox"`), "/pagination/pageSize": json.RawMessage(`20`), "/pagination/next": json.RawMessage(`""`)}
	if err := registry.validateRequestPaths(method, fields); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"first page", `{"keyword":"Vilox","pagination":{"pageSize":20}}`, true},
		{"next page", `{"keyword":"Vilox","pagination":{"pageSize":20,"next":"page-two-token"}}`, false},
		{"different size", `{"keyword":"Vilox","pagination":{"pageSize":37}}`, false},
		{"different keyword", `{"keyword":"Other","pagination":{"pageSize":20}}`, false},
		{"missing pagination", `{"keyword":"Vilox"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire, err := registry.Encode(method, json.RawMessage(tc.body), true)
			if err != nil {
				t.Fatal(err)
			}
			got, err := registry.matchesRequest(method, wire, "", fields)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("match=%v, want=%v", got, tc.want)
			}
		})
	}
	fields["/pagination/pageSize"] = json.RawMessage(`"20"`)
	if err := registry.validateRequestPaths(method, fields); err == nil || !strings.Contains(err.Error(), "32-bit") {
		t.Fatalf("stringified int32 identity accepted: %v", err)
	}
	if err := registry.validateRequestPaths(method, map[string]json.RawMessage{"/pn": json.RawMessage(`1`)}); err == nil {
		t.Fatal("obsolete pn accepted")
	}
}
