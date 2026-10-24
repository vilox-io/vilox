package orchestrator

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
)

type FlowExportArchive struct {
	ArchiveBase64 string `json:"archiveBase64"`
	FileName      string `json:"fileName"`
	ContentType   string `json:"contentType"`
}

const flowExportReadme = `# Vilox Flow export

This archive contains case.vilox.ts and its validated mock-scopes.json.
The TypeScript embeds the saved Flow and its input values. The JSON file
preserves the draft's complete Mock scopes; {} explicitly means this draft
contains no Mock scopes. Project configuration is supplied by the importing workspace.

Extract both files into your existing Vilox author project, retaining their
relative paths. Collect and run them with the matching Vilox runtime, which
provides the built-in @vilox/test module; bare Node does not resolve it. The project still owns
its App identities, install/reset artifacts and other dependencies;
this archive does not create an independently configured App environment.

Merge the JSON into your existing vilox.config.ts. Preserve every existing
configuration field and Mock scope. Review any same-name scope before merging:
the imported scope takes precedence in the example below. Rename both the
scope in the exported Flow and the JSON key if a collision must be avoided.
Move the current default configuration object into existingConfig, retaining
its full contents. The following is a complete minimal example; keep your
actual app, assets, run and other fields in existingConfig:

    import { defineConfig } from '@vilox/test';
    import exportedMockScopes from './mock-scopes.json';

    const existingConfig: Record<string, unknown> & {
      mockScopes?: Record<string, unknown>;
    } = {
      // Keep the full existing project configuration here.
    };

    export default defineConfig({
      ...existingConfig,
      mockScopes: {
        ...existingConfig.mockScopes,
        ...exportedMockScopes,
      },
    });

Do not replace an existing configuration file with an empty example. If the
project also declares network.mockset scopes, explicitly resolve same-name
scopes there: collection merges that asset after the project configuration.
Collect case.vilox.ts in Studio or with case.collect, review the collected
checks and Mock scopes, then try/freeze the new definition. Exporting does not
apply rules to existing capture sessions or assert that the test has passed.
`

// ExportDraft keeps author code, values and Mock scopes together without
// writing into the author's project or exporting the workspace's credentials.
func (o *Orchestrator) ExportDraft(ctx context.Context, workspace, caseID string, expectedRevision int64) (FlowExportArchive, error) {
	if expectedRevision < 1 {
		return FlowExportArchive{}, errors.New("CASE_DRAFT_REVISION_REQUIRED")
	}
	draft, _, _, err := o.readCollectionDraft(ctx, workspace, caseID, expectedRevision)
	if err != nil {
		return FlowExportArchive{}, err
	}
	if draft.SourceKind != "flow" {
		return FlowExportArchive{}, errors.New("FLOW_DRAFT_REQUIRED")
	}
	if draft.MockScopes == nil {
		draft.MockScopes = map[string]any{}
	}
	if err := validateMockScopes(ctx, draft.MockScopes); err != nil {
		return FlowExportArchive{}, err
	}
	if o.Workers == nil {
		return FlowExportArchive{}, errors.New("WORKER_UNAVAILABLE")
	}
	source, err := o.Workers.ExportFlow(ctx, draft.Source, draft.Inputs)
	if err != nil {
		return FlowExportArchive{}, err
	}
	rules, err := json.MarshalIndent(draft.MockScopes, "", "  ")
	if err != nil {
		return FlowExportArchive{}, err
	}
	rules = append(rules, '\n')
	var output bytes.Buffer
	archive := zip.NewWriter(&output)
	for _, file := range []struct {
		name string
		body []byte
	}{{"case.vilox.ts", []byte(source)}, {"mock-scopes.json", rules}, {"README.md", []byte(flowExportReadme)}} {
		header := &zip.FileHeader{Name: file.name, Method: zip.Deflate}
		header.SetMode(0600)
		entry, err := archive.CreateHeader(header)
		if err != nil {
			return FlowExportArchive{}, err
		}
		if _, err = entry.Write(file.body); err != nil {
			return FlowExportArchive{}, err
		}
	}
	if err := archive.Close(); err != nil {
		return FlowExportArchive{}, err
	}
	return FlowExportArchive{ArchiveBase64: base64.StdEncoding.EncodeToString(output.Bytes()), FileName: "vilox-case.zip", ContentType: "application/zip"}, nil
}
