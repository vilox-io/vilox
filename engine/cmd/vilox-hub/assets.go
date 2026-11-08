package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"dev.vilox/engine/internal/hub"
)

// These file adapters call the same version methods as rpc. They never import
// an asset into an Engine or accept the supplied baseline on anyone's behalf.
func assetCommand(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "publish" && args[0] != "get" {
		return fmt.Errorf("usage: vilox-hub asset publish|get --url --schema --token-file --team --project --request-id [explicit source/output file]")
	}
	f := flag.NewFlagSet("asset "+args[0], flag.ContinueOnError)
	address := f.String("url", "", "explicit Hub HTTPS or loopback HTTP origin")
	tokenFile := f.String("token-file", "", "absolute private token file")
	schema := f.String("schema", "", "authoritative Hub schema path")
	team := f.String("team", "", "team id")
	project := f.String("project", "", "project id")
	request := f.String("request-id", "", "original request id; retain it on an unknown response")
	var kind, name, sourceFile, versionID, output *string
	if args[0] == "publish" {
		kind = f.String("kind", "", "case, mock, descriptor or baseline")
		name = f.String("name", "", "shared version name")
		sourceFile = f.String("source-file", "", "absolute original UTF-8 source file; descriptor/baseline use their source JSON")
	} else {
		versionID = f.String("version-id", "", "exact immutable version id")
		output = f.String("output", "", "absolute new output file for the exact original source bytes")
	}
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if len(f.Args()) != 0 || *team == "" || *project == "" || *request == "" {
		return fmt.Errorf("team, project and request-id are required; unexpected positional arguments are not accepted")
	}
	token, err := privateFile(*tokenFile)
	if err != nil {
		return err
	}
	client, err := hub.NewClient(*address, strings.TrimSpace(string(token)), *schema)
	if err != nil {
		return err
	}
	r := hub.Request{Protocol: hub.Protocol, RequestID: *request, TeamID: *team, ProjectID: *project}
	var submittedSource string
	if args[0] == "publish" {
		if !filepath.IsAbs(*sourceFile) {
			return fmt.Errorf("source-file must be an absolute path")
		}
		data, err := os.ReadFile(*sourceFile)
		if err != nil {
			return err
		}
		if !utf8.Valid(data) {
			return fmt.Errorf("source-file must contain UTF-8 bytes; binary descriptors belong in descriptorBase64")
		}
		if err = hub.ValidateVersionSource(*kind, string(data)); err != nil {
			return err
		}
		submittedSource = string(data)
		r.Method = "versions.publish"
		r.Params = mustJSON(map[string]any{"kind": *kind, "name": *name, "source": submittedSource})
	} else {
		if !filepath.IsAbs(*output) || *versionID == "" {
			return fmt.Errorf("an exact version-id and absolute new output path are required")
		}
		r.Method = "versions.get"
		r.Params = mustJSON(map[string]any{"versionId": *versionID})
	}
	var version hub.Version
	if err = client.Call(ctx, r, &version); err != nil {
		return err
	}
	if err = hub.ValidateVersion(version); err != nil {
		return err
	}
	if args[0] == "publish" {
		if version.Kind != *kind || version.Name != *name || version.Source != submittedSource {
			return fmt.Errorf("the published version does not match the original source request")
		}
		return json.NewEncoder(os.Stdout).Encode(version)
	}
	if version.ID != *versionID {
		return fmt.Errorf("the Hub returned a different version identity")
	}
	if err = writeAssetSource(*output, []byte(version.Source)); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"versionId": version.ID, "kind": version.Kind, "sha256": version.SHA256, "publishedBy": version.PublishedBy, "output": *output})
}

// Publish the verified bytes atomically without replacing an existing file.
func writeAssetSource(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".vilox-asset-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if n, err := f.Write(data); err != nil {
		f.Close()
		return err
	} else if n != len(data) {
		f.Close()
		return io.ErrShortWrite
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Link(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
