// Package bsr is the company schema provider, separate from proxy transport.
// management.proto source: bapis 73a68c1a4cafd798d250ec835d15b6d9c0d1fc0b,
// infra/service/bsr/bsr.proto. No dependency on the Bmitm application.
package bsr

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

//go:embed management.proto
var contract string

type Client struct {
	base string
	http *http.Client
	file protoreflect.FileDescriptor
}
type Snapshot struct {
	Reference     string                          `json:"reference"`
	ModuleCommits map[string]string               `json:"moduleCommits"`
	FailedModules map[string]string               `json:"failedModules"`
	CreatedAt     int64                           `json:"createdAt"`
	Descriptors   *descriptorpb.FileDescriptorSet `json:"-"`
}

func New(base string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("BSR requires an explicit HTTPS origin")
	}
	compiler := protocompile.Compiler{Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{Accessor: protocompile.SourceAccessorFromMap(map[string]string{"management.proto": contract})})}
	files, err := compiler.Compile(context.Background(), "management.proto")
	if err != nil {
		return nil, err
	}
	return &Client{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 60 * time.Second}, file: files[0]}, nil
}
func (c *Client) message(name string) *dynamicpb.Message {
	return dynamicpb.NewMessage(c.file.Messages().ByName(protoreflect.Name(name)))
}
func field(m *dynamicpb.Message, name string) protoreflect.FieldDescriptor {
	return m.Descriptor().Fields().ByName(protoreflect.Name(name))
}
func (c *Client) call(ctx context.Context, method string, input, output *dynamicpb.Message) error {
	b, err := proto.Marshal(input)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+"/buf.bsr.management.v1.Management/"+method, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/proto")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("BSR %s returned HTTP %d", method, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	return proto.Unmarshal(body, output)
}
func (c *Client) References(ctx context.Context) ([]string, error) {
	in, out := c.message("ListReferencesRequest"), c.message("ListReferencesResponse")
	if err := c.call(ctx, "ListReferences", in, out); err != nil {
		return nil, err
	}
	list := out.Get(field(out, "references")).List()
	refs := make([]string, 0, list.Len())
	for i := 0; i < list.Len(); i++ {
		refs = append(refs, list.Get(i).String())
	}
	return refs, nil
}
func (c *Client) Download(ctx context.Context, owner, reference string) (*Snapshot, error) {
	if owner == "" || reference == "" {
		return nil, fmt.Errorf("owner and reference are required")
	}
	in, out := c.message("DumpDescriptionsRequest"), c.message("DumpDescriptionsResponse")
	in.Set(field(in, "reference"), protoreflect.ValueOfString(reference))
	selectors := in.Mutable(field(in, "selector")).List()
	sel := selectors.NewElement().Message()
	byOwner := sel.Mutable(sel.Descriptor().Fields().ByName("by_owner")).Message()
	byOwner.Set(byOwner.Descriptor().Fields().ByName("owner"), protoreflect.ValueOfString(owner))
	selectors.Append(protoreflect.ValueOfMessage(sel))
	if err := c.call(ctx, "DumpDescriptions", in, out); err != nil {
		return nil, err
	}
	location := out.Get(field(out, "download_url")).String()
	u, err := url.Parse(location)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("BSR returned a non-HTTPS download location")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", location, nil)
	if err != nil {
		return nil, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("BSR descriptor download returned HTTP %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, (128<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > 128<<20 {
		return nil, fmt.Errorf("descriptor exceeds limit")
	}
	return c.parse(b, reference)
}
func (c *Client) parse(b []byte, reference string) (*Snapshot, error) {
	envelope := c.message("DumpDescriptionsFile")
	if err := proto.Unmarshal(b, envelope); err != nil {
		return nil, err
	}
	actual := envelope.Get(field(envelope, "reference")).String()
	if actual != reference {
		return nil, fmt.Errorf("descriptor reference differs from requested branch")
	}
	result := &Snapshot{Reference: actual, ModuleCommits: map[string]string{}, FailedModules: map[string]string{}, CreatedAt: envelope.Get(field(envelope, "created_at")).Int(), Descriptors: &descriptorpb.FileDescriptorSet{}}
	for name, dest := range map[string]map[string]string{"module_commit": result.ModuleCommits, "failed_modules": result.FailedModules} {
		envelope.Get(field(envelope, name)).Map().Range(func(k protoreflect.MapKey, v protoreflect.Value) bool { dest[k.String()] = v.String(); return true })
	}
	list := envelope.Get(field(envelope, "file_descriptor_protos")).List()
	for i := 0; i < list.Len(); i++ {
		raw, err := proto.Marshal(list.Get(i).Message().Interface())
		if err != nil {
			return nil, err
		}
		fd := &descriptorpb.FileDescriptorProto{}
		if err = proto.Unmarshal(raw, fd); err != nil {
			return nil, err
		}
		result.Descriptors.File = append(result.Descriptors.File, fd)
	}
	if len(result.Descriptors.File) == 0 {
		return nil, fmt.Errorf("BSR returned no descriptors")
	}
	return result, nil
}
