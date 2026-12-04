package bilibili

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"path"
	"sort"
	"strings"

	"dev.vilox/engine/extensions/bilibili/internal/netplane"
	"dev.vilox/engine/internal/digest"
	"github.com/bufbuild/protocompile/ast"
	"github.com/bufbuild/protocompile/parser"
	"github.com/bufbuild/protocompile/reporter"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

type BapisInput struct {
	Repository string   `json:"repository"`
	Directory  string   `json:"directory,omitempty"`
	Reference  string   `json:"reference"`
	Roots      []string `json:"roots"`
	// Includes is an explicit frozen import closure (for example protoc's
	// standard Google schemas); no compiler or filesystem fallback is hidden.
	Includes map[string]string `json:"includes,omitempty"`
}

// CompileBapis reads the selected commit without checkout, fetch, or worktree
// mutation. Only the requested roots and their parsed import closure are read.
func CompileBapis(ctx context.Context, input BapisInput) (DescriptorBundle, error) {
	if input.Repository == "" || input.Reference == "" || len(input.Roots) == 0 || input.Directory != "" && !protoPath(input.Directory) {
		return DescriptorBundle{}, errors.New("BILIBILI_BAPIS_SOURCE_INVALID")
	}
	command := exec.CommandContext(ctx, "git", "-C", input.Repository, "rev-parse", "--verify", "--end-of-options", input.Reference+"^{commit}")
	command.Env = gitEnv()
	resolved, err := command.Output()
	if err != nil {
		return DescriptorBundle{}, errors.New("BILIBILI_BAPIS_REFERENCE_UNAVAILABLE")
	}
	commit := strings.TrimSpace(string(resolved))
	if len(commit) != 40 && len(commit) != 64 {
		return DescriptorBundle{}, errors.New("BILIBILI_BAPIS_COMMIT_INVALID")
	}
	for _, char := range commit {
		if !strings.ContainsRune("0123456789abcdef", char) {
			return DescriptorBundle{}, errors.New("BILIBILI_BAPIS_COMMIT_INVALID")
		}
	}
	sources := map[string]string{}
	for _, root := range input.Roots {
		if _, shadowed := input.Includes[root]; shadowed {
			return DescriptorBundle{}, errors.New("BILIBILI_BAPIS_ROOT_SOURCE_CONFLICT")
		}
	}
	charge := 0
	var visit func(string) error
	visit = func(name string) error {
		if !protoPath(name) || !strings.HasSuffix(name, ".proto") {
			return errors.New("BILIBILI_BAPIS_IMPORT_INVALID")
		}
		if _, exists := sources[name]; exists {
			return nil
		}
		var data []byte
		if supplied, exists := input.Includes[name]; exists {
			data = []byte(supplied)
		} else {
			var err error
			data, err = gitProtoSource(ctx, input.Repository, commit+":"+path.Join(input.Directory, name))
			if err != nil {
				return errors.New("BILIBILI_BAPIS_IMPORT_UNAVAILABLE: " + name)
			}
		}
		charge += len(data)
		if charge > 16<<20 {
			return errors.New("BILIBILI_BAPIS_CLOSURE_TOO_LARGE")
		}
		sources[name] = string(data)
		file, err := parser.Parse(name, bytes.NewReader(data), reporter.NewHandler(nil))
		if err != nil {
			return errors.New("BILIBILI_BAPIS_PROTO_INVALID: " + err.Error())
		}
		for _, declaration := range file.Decls {
			if imported, ok := declaration.(*ast.ImportNode); ok {
				if err := visit(imported.Name.AsString()); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, root := range input.Roots {
		if err := visit(root); err != nil {
			return DescriptorBundle{}, err
		}
	}
	schemas, err := netplane.CompileProto(ctx, sources, input.Roots)
	if err != nil {
		return DescriptorBundle{}, err
	}
	set := &descriptorpb.FileDescriptorSet{}
	schemas.Files.RangeFiles(func(file protoreflect.FileDescriptor) bool {
		set.File = append(set.File, protodesc.ToFileDescriptorProto(file))
		return true
	})
	sort.Slice(set.File, func(i, j int) bool { return set.File[i].GetName() < set.File[j].GetName() })
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(set)
	if err != nil {
		return DescriptorBundle{}, err
	}
	return DescriptorBundle{Descriptor: data, Complete: true, Source: DescriptorSource{Kind: "bapis", Endpoint: input.Repository, Reference: input.Reference, Commit: commit, SHA256: digest.Hash(data)}}, nil
}

func gitProtoSource(ctx context.Context, repository, object string) ([]byte, error) {
	command := exec.CommandContext(ctx, "git", "-C", repository, "show", object)
	command.Env = gitEnv()
	output, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = command.Start(); err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(output, 16<<20+1))
	if len(data) > 16<<20 || readErr != nil {
		_ = command.Process.Kill()
	}
	waitErr := command.Wait()
	if len(data) > 16<<20 {
		return nil, errors.New("BILIBILI_BAPIS_CLOSURE_TOO_LARGE")
	}
	return data, errors.Join(readErr, waitErr)
}

func ImportDescriptor(data []byte, reference string) (DescriptorBundle, error) {
	if len(data) > 16<<20 || len(data) == 0 || reference == "" {
		return DescriptorBundle{}, errors.New("BILIBILI_DESCRIPTOR_SOURCE_INVALID")
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(data, &set); err != nil || len(set.File) == 0 {
		return DescriptorBundle{}, errors.New("BILIBILI_DESCRIPTOR_FILES_REQUIRED")
	}
	if _, err := netplane.DescriptorSet(data); err != nil {
		return DescriptorBundle{}, err
	}
	return DescriptorBundle{Descriptor: data, Complete: true, Source: DescriptorSource{Kind: "desc", Reference: reference, SHA256: digest.Hash(data)}}, nil
}

func protoPath(name string) bool {
	return name != "" && name != "." && !strings.HasPrefix(name, "/") && !strings.HasPrefix(name, "../") && path.Clean(name) == name && !strings.ContainsAny(name, "\\\x00")
}
