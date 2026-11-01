package bilibili

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"dev.vilox/engine/internal/digest"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestBSRActualManagementWireDownloadAndReferenceProvenance(t *testing.T) {
	file := &descriptorpb.FileDescriptorProto{Name: proto.String("sample.proto"), Package: proto.String("sample"), Syntax: proto.String("proto3"), MessageType: []*descriptorpb.DescriptorProto{{Name: proto.String("Request")}}}
	fileBytes, _ := proto.Marshal(file)
	dump := protoBytes(nil, 1, []byte("release"))
	dump = protoBytes(dump, 2, fileBytes)
	dump = protoBytes(dump, 3, protoBytes(protoBytes(nil, 1, []byte("sample/api")), 2, []byte("commit-one")))
	var endpoint string
	requests := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer fixture-credential" {
			t.Error("caller-owned credential was not used")
		}
		switch r.URL.Path {
		case "/buf.bsr.management.v1.Management/DumpDescriptions":
			body, _ := io.ReadAll(r.Body)
			// DumpDescriptionsRequest: selector[0].by_owner.owner + reference.
			if r.Method != "POST" || r.Header.Get("Content-Type") != "application/proto" || hex.EncodeToString(body) != "0a0c0a0a0a0862696c6962696c69120772656c65617365" {
				t.Error("management request disagrees with supplied bsr.proto", r.Method, hex.EncodeToString(body))
			}
			_, _ = w.Write(protoBytes(nil, 1, []byte(endpoint+"/dump?signature=fixture-only")))
		case "/dump":
			_, _ = w.Write(dump)
		case "/buf.bsr.management.v1.Management/ListReferences":
			_, _ = w.Write(protoBytes(protoBytes(nil, 1, []byte("master")), 1, []byte("release")))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	endpoint = server.URL
	t.Setenv("VILOX_TEST_BSR_AUTH", "Bearer fixture-credential")
	client := RemoteClient{Config: RemoteConfig{BaseURL: endpoint, AuthorizationEnv: "VILOX_TEST_BSR_AUTH"}}
	bundle, err := client.BSRFetch(context.Background(), []string{"bilibili"}, "release")
	if err != nil {
		t.Fatal(err)
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(bundle.Descriptor, &set); err != nil || len(set.File) != 1 || !proto.Equal(set.File[0], file) {
		t.Fatal("download was not converted from DumpDescriptionsFile", &set, err)
	}
	if !bundle.Complete || bundle.Source.Reference != "release" || bundle.Source.ModuleCommits["sample/api"] != "commit-one" || bundle.Source.SHA256 != digest.Hash(bundle.Descriptor) {
		t.Fatal("lost descriptor identity", bundle.Source)
	}
	encoded, _ := json.Marshal(bundle)
	if strings.Contains(string(encoded), "credential") || strings.Contains(string(encoded), "signature") {
		t.Fatal("credential or signed download URL entered provenance")
	}
	refs, err := client.BSRReferences(context.Background(), "sample/api")
	if err != nil || !reflect.DeepEqual(refs, []string{"master", "release"}) || len(requests) != 3 {
		t.Fatal(refs, requests, err)
	}
}

func TestRemoteDownloadDoesNotForwardCredentialsToAnotherOrigin(t *testing.T) {
	download := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("management credentials crossed origins")
		}
		_, _ = w.Write([]byte("downloaded"))
	}))
	defer download.Close()
	management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, download.URL, 302) }))
	defer management.Close()
	t.Setenv("VILOX_TEST_REMOTE_AUTH", "Bearer private-fixture")
	client := RemoteClient{Config: RemoteConfig{BaseURL: management.URL, AuthorizationEnv: "VILOX_TEST_REMOTE_AUTH"}}
	if body, err := client.read(context.Background(), "GET", "/redirect", "", nil); err != nil || string(body) != "downloaded" {
		t.Fatal(string(body), err)
	}
	if body, err := client.read(context.Background(), "GET", download.URL, "", nil); err != nil || string(body) != "downloaded" {
		t.Fatal(string(body), err)
	}
}

func TestHassanHostsAndRulesUseReadOnlyProtocolWithoutSilentFallback(t *testing.T) {
	pages := []int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ep/admin/hassan/v2/uat/hosts/dep/query":
			if r.Method != "GET" || r.URL.Query().Get("id") != "6" {
				t.Error("wrong verified UAT mapping")
			}
			_, _ = w.Write([]byte("192.0.2.1 fixture.invalid\n"))
		case "/custom/fat1":
			_, _ = w.Write([]byte("192.0.2.3 fixture.invalid\n"))
		case "/ruler/rule-open/query":
			var request struct {
				Page int    `json:"page_num"`
				Size int    `json:"page_size"`
				Env  string `json:"env"`
			}
			_ = json.NewDecoder(r.Body).Decode(&request)
			if r.Method != "POST" || request.Size != 50 || request.Env != "uat" {
				t.Error("wrong read-only rule query", request)
			}
			pages = append(pages, request.Page)
			rules := []any{}
			for index := (request.Page - 1) * 50; index < request.Page*50 && index < 51; index++ {
				rules = append(rules, map[string]any{"id": index, "path": "/fixture"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"rules": rules, "total": 51}})
		default:
			w.WriteHeader(403)
			_, _ = w.Write([]byte("private remote failure"))
		}
	}))
	defer server.Close()
	client := RemoteClient{Config: RemoteConfig{BaseURL: server.URL}}
	plan, err := client.HassanHosts(context.Background(), HassanFetchInput{Environment: "uat", Overrides: map[string]string{"fixture.invalid": "192.0.2.2"}, Color: "canary"})
	if err != nil || plan.Hosts["fixture.invalid"] != "192.0.2.2" || plan.Cache == nil || plan.RequestHeaders["x1-bilispy-color"] != "canary" {
		t.Fatal(plan, err)
	}
	if _, err = client.HassanHosts(context.Background(), HassanFetchInput{Environment: "fat1"}); err == nil || err.Error() != "BILIBILI_HASSAN_HOSTS_PATH_REQUIRED" {
		t.Fatal("invented undocumented FAT1 default", err)
	}
	if plan, err = client.HassanHosts(context.Background(), HassanFetchInput{Environment: "fat1", HostsPath: "/custom/fat1"}); err != nil || plan.Hosts["fixture.invalid"] != "192.0.2.3" {
		t.Fatal(plan, err)
	}
	rules, err := client.HassanRules(context.Background(), "uat")
	if err != nil || len(rules) != 51 || !reflect.DeepEqual(pages, []int{1, 2}) {
		t.Fatal(len(rules), pages, err)
	}
	if _, err = client.read(context.Background(), "GET", "/denied", "", nil); err == nil || err.Error() != "BILIBILI_REMOTE_HTTP_STATUS: 403" {
		t.Fatal("remote error body exposed or failure hidden", err)
	}
}
