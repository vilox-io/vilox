package bilibili

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"dev.vilox/engine/internal/digest"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"
)

const remoteLimit = 32 << 20

// RemoteConfig names a caller-managed credential; secret values never enter a
// manifest, command argument, result, provenance record, or diagnostic.
type RemoteConfig struct {
	BaseURL          string `json:"baseUrl"`
	AuthorizationEnv string `json:"authorizationEnv,omitempty"`
}

type RemoteClient struct {
	Config RemoteConfig
	HTTP   *http.Client
}

func (c RemoteClient) read(ctx context.Context, method, path, contentType string, body []byte) ([]byte, error) {
	base, err := url.Parse(c.Config.BaseURL)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || base.Scheme != "http" && base.Scheme != "https" {
		return nil, errors.New("BILIBILI_REMOTE_BASE_URL_INVALID")
	}
	reference, err := url.Parse(path)
	if err != nil || reference.User != nil || reference.Fragment != "" {
		return nil, errors.New("BILIBILI_REMOTE_RESOURCE_INVALID")
	}
	target := base.ResolveReference(reference)
	if target.Scheme != "http" && target.Scheme != "https" || target.Host == "" {
		return nil, errors.New("BILIBILI_REMOTE_RESOURCE_INVALID")
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("BILIBILI_REMOTE_REQUEST_INVALID")
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	if c.Config.AuthorizationEnv != "" && target.Scheme == base.Scheme && target.Host == base.Host {
		secret, exists := os.LookupEnv(c.Config.AuthorizationEnv)
		if !exists || strings.TrimSpace(secret) == "" {
			return nil, errors.New("BILIBILI_REMOTE_CREDENTIAL_REQUIRED")
		}
		request.Header.Set("Authorization", secret)
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	copy := *client
	previousRedirect := client.CheckRedirect
	copy.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if next.URL.Scheme != base.Scheme || next.URL.Host != base.Host {
			next.Header.Del("Authorization")
		}
		if previousRedirect != nil {
			return previousRedirect(next, via)
		}
		if len(via) >= 10 {
			return errors.New("BILIBILI_REMOTE_REDIRECT_LIMIT")
		}
		return nil
	}
	response, err := copy.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("BILIBILI_REMOTE_TRANSPORT_FAILED")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("BILIBILI_REMOTE_HTTP_STATUS: %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, remoteLimit+1))
	if err != nil {
		return nil, errors.New("BILIBILI_REMOTE_BODY_UNREADABLE")
	}
	if len(data) > remoteLimit {
		return nil, errors.New("BILIBILI_REMOTE_BODY_TOO_LARGE")
	}
	return data, nil
}

type DescriptorSource struct {
	Kind          string            `json:"kind"`
	Endpoint      string            `json:"endpoint,omitempty"`
	Reference     string            `json:"reference"`
	Owners        []string          `json:"owners,omitempty"`
	Commit        string            `json:"commit,omitempty"`
	ModuleCommits map[string]string `json:"moduleCommits,omitempty"`
	FailedModules map[string]string `json:"failedModules,omitempty"`
	SHA256        string            `json:"sha256"`
}

type DescriptorBundle struct {
	Descriptor []byte           `json:"descriptorBase64"`
	Source     DescriptorSource `json:"source"`
	Complete   bool             `json:"complete"`
}

// BSRFetch follows the existing management.proto wire contract. In particular,
// the downloaded object is DumpDescriptionsFile, not FileDescriptorSet.
func (c RemoteClient) BSRFetch(ctx context.Context, owners []string, reference string) (DescriptorBundle, error) {
	if len(owners) == 0 || strings.TrimSpace(reference) == "" {
		return DescriptorBundle{}, errors.New("BILIBILI_BSR_OWNER_AND_REFERENCE_REQUIRED")
	}
	var request []byte
	for _, owner := range owners {
		if strings.TrimSpace(owner) == "" {
			return DescriptorBundle{}, errors.New("BILIBILI_BSR_OWNER_REQUIRED")
		}
		byOwner := protoBytes(nil, 1, []byte(owner))
		request = protoBytes(request, 1, protoBytes(nil, 1, byOwner))
	}
	request = protoBytes(request, 2, []byte(reference))
	response, err := c.read(ctx, http.MethodPost, "/buf.bsr.management.v1.Management/DumpDescriptions", "application/proto", request)
	if err != nil {
		return DescriptorBundle{}, err
	}
	fields, err := wireFields(response)
	if err != nil || len(fields[1]) != 1 || len(fields[1][0]) == 0 {
		return DescriptorBundle{}, errors.New("BILIBILI_BSR_DOWNLOAD_URL_MISSING")
	}
	dump, err := c.read(ctx, http.MethodGet, string(fields[1][0]), "", nil)
	if err != nil {
		return DescriptorBundle{}, err
	}
	fields, err = wireFields(dump)
	if err != nil {
		return DescriptorBundle{}, err
	}
	set := &descriptorpb.FileDescriptorSet{}
	for _, data := range fields[2] {
		file := new(descriptorpb.FileDescriptorProto)
		if err := proto.Unmarshal(data, file); err != nil {
			return DescriptorBundle{}, errors.New("BILIBILI_BSR_DESCRIPTOR_INVALID")
		}
		set.File = append(set.File, file)
	}
	if len(set.File) == 0 || len(fields[1]) != 1 || string(fields[1][0]) != reference {
		return DescriptorBundle{}, errors.New("BILIBILI_BSR_DESCRIPTOR_REFERENCE_MISMATCH")
	}
	if _, err := protodesc.NewFiles(set); err != nil {
		return DescriptorBundle{}, errors.New("BILIBILI_BSR_DESCRIPTOR_INVALID")
	}
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(set)
	if err != nil {
		return DescriptorBundle{}, err
	}
	commits, err := wireStringMap(fields[3])
	if err != nil {
		return DescriptorBundle{}, err
	}
	failed, err := wireStringMap(fields[4])
	if err != nil {
		return DescriptorBundle{}, err
	}
	return DescriptorBundle{Descriptor: encoded, Complete: len(failed) == 0, Source: DescriptorSource{Kind: "bsr", Endpoint: c.Config.BaseURL, Reference: reference, Owners: owners, ModuleCommits: commits, FailedModules: failed, SHA256: digest.Hash(encoded)}}, nil
}

func (c RemoteClient) BSRReferences(ctx context.Context, module string) ([]string, error) {
	if module == "" {
		return nil, errors.New("BILIBILI_BSR_MODULE_REQUIRED")
	}
	response, err := c.read(ctx, http.MethodPost, "/buf.bsr.management.v1.Management/ListReferences", "application/proto", protoBytes(nil, 1, []byte(module)))
	if err != nil {
		return nil, err
	}
	fields, err := wireFields(response)
	if err != nil {
		return nil, err
	}
	result := []string{}
	for _, value := range fields[1] {
		result = append(result, string(value))
	}
	return result, nil
}

func protoBytes(data []byte, number protowire.Number, value []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(data, number, protowire.BytesType), value)
}

func wireFields(data []byte) (map[protowire.Number][][]byte, error) {
	fields := map[protowire.Number][][]byte{}
	for len(data) != 0 {
		number, kind, consumed := protowire.ConsumeTag(data)
		if consumed < 0 {
			return nil, errors.New("BILIBILI_REMOTE_PROTO_INVALID")
		}
		data = data[consumed:]
		if kind == protowire.BytesType {
			value, count := protowire.ConsumeBytes(data)
			if count < 0 {
				return nil, errors.New("BILIBILI_REMOTE_PROTO_INVALID")
			}
			fields[number], data = append(fields[number], value), data[count:]
		} else {
			count := protowire.ConsumeFieldValue(number, kind, data)
			if count < 0 {
				return nil, errors.New("BILIBILI_REMOTE_PROTO_INVALID")
			}
			data = data[count:]
		}
	}
	return fields, nil
}

func wireStringMap(entries [][]byte) (map[string]string, error) {
	result := map[string]string{}
	for _, entry := range entries {
		fields, err := wireFields(entry)
		if err != nil || len(fields[1]) != 1 || len(fields[2]) > 1 {
			return nil, errors.New("BILIBILI_REMOTE_PROTO_INVALID")
		}
		value := ""
		if len(fields[2]) == 1 {
			value = string(fields[2][0])
		}
		result[string(fields[1][0])] = value
	}
	return result, nil
}

type HassanFetchInput struct {
	RemoteConfig
	Environment string            `json:"environment"`
	HostsPath   string            `json:"hostsPath,omitempty"`
	Overrides   map[string]string `json:"overrides,omitempty"`
	Color       string            `json:"color,omitempty"`
}

func (c RemoteClient) HassanHosts(ctx context.Context, input HassanFetchInput) (EnvironmentPlan, error) {
	path := input.HostsPath
	if path == "" {
		switch input.Environment {
		case "uat":
			path = "/ep/admin/hassan/v2/uat/hosts/dep/query?id=6"
		case "pre":
			path = "/ep/admin/hassan/v2/uat/hosts/dep/query?id=7"
		default:
			return EnvironmentPlan{}, errors.New("BILIBILI_HASSAN_HOSTS_PATH_REQUIRED")
		}
	}
	data, err := c.read(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return EnvironmentPlan{}, err
	}
	text := string(data)
	return PlanEnvironment(EnvironmentInput{Environment: input.Environment, HostsText: &text, Overrides: input.Overrides, Color: input.Color})
}

func (c RemoteClient) HassanRules(ctx context.Context, environment string) ([]json.RawMessage, error) {
	if environment == "" {
		return nil, errors.New("BILIBILI_HASSAN_ENVIRONMENT_REQUIRED")
	}
	result := []json.RawMessage{}
	totalBytes := 0
	for page := 1; ; page++ {
		request, _ := json.Marshal(map[string]any{"page_size": 50, "page_num": page, "env": environment})
		body, err := c.read(ctx, http.MethodPost, "/ruler/rule-open/query", "application/json", request)
		if err != nil {
			return nil, err
		}
		totalBytes += len(body)
		if totalBytes > remoteLimit {
			return nil, errors.New("BILIBILI_REMOTE_BODY_TOO_LARGE")
		}
		var response struct {
			Code int `json:"code"`
			Data struct {
				Rules []json.RawMessage `json:"rules"`
				Total *int              `json:"total"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &response) != nil || response.Code != 0 || response.Data.Total == nil || *response.Data.Total < 0 || len(response.Data.Rules) == 0 && page*50 <= *response.Data.Total {
			return nil, errors.New("BILIBILI_HASSAN_RULE_RESPONSE_INVALID")
		}
		result = append(result, response.Data.Rules...)
		if page*50 >= *response.Data.Total {
			return result, nil
		}
	}
}
