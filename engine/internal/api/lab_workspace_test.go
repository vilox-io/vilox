package api

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertLabConfigPlatforms(t *testing.T, config []byte, want map[string]labConfigPlatformFields) {
	t.Helper()
	if _, _, _, err := labTSAppObject(config); err != nil {
		t.Fatalf("parse app object: %v\n%s", err, config)
	}
	for platform, expected := range want {
		fields, found, err := parseLabConfigPlatform(config, platform)
		if err != nil || !found {
			t.Fatalf("parse %s: found=%v err=%v\n%s", platform, found, err, config)
		}
		if fields != expected {
			t.Fatalf("%s fields = %#v, want %#v\n%s", platform, fields, expected, config)
		}
	}
}

func TestMergeLabConfigPreservesEditsAndUpdatesPreparedPlatform(t *testing.T) {
	existing := []byte(`import { defineConfig } from '@vilox/test';

// top note: fake ios: { id, artifact: 'ignored' }
const id = 'dev.vilox.fixture';
const sample = 'value, with } brace and // text';

export default defineConfig({
  run: {
    timeoutMs: 12345,
    nested: [{ name: 'a,b', flag: true }, { name: 'c}', flag: false }],
    /* block comment with } and android: { */
  },
  app: {
    // keep android comment
    android: {
      id,
      artifact: {
        simulator: 'apps/missing-android.apk',
        physical: 'apps/android-physical.apk',
      },
      webviewPort: 9222, // keep port
    },
  },
});
`)
	android := labInstalledPlatform{AppID: "dev.vilox.fixture", Artifact: "apps/lab-android.apk"}
	ios := labInstalledPlatform{AppID: "dev.vilox.fixture", Artifact: "apps/lab-ios.app"}
	entries := map[string]labInstalledPlatform{"android": android, "ios": ios}
	prepared := []labPreparedPlatform{
		{
			platform:    "android",
			entry:       android,
			configBlock: "android: { id, artifact: { simulator: 'apps/lab-android.apk' } }",
		},
		{
			platform:    "ios",
			entry:       ios,
			configBlock: "ios: { id, artifact: { simulator: 'apps/lab-ios.app' } }",
		},
	}

	merged, changed, err := mergeLabConfig(existing, entries, prepared)
	if err != nil {
		t.Fatalf("mergeLabConfig: %v", err)
	}
	if !changed {
		t.Fatal("mergeLabConfig reported no change")
	}
	config := string(merged)
	for _, want := range []string{
		"// top note: fake ios",
		"const sample = 'value, with } brace and // text';",
		"nested: [{ name: 'a,b', flag: true }, { name: 'c}', flag: false }],",
		"/* block comment with } and android: { */",
		"// keep android comment",
		"physical: 'apps/android-physical.apk'",
		"webviewPort: 9222, // keep port",
		"apps/lab-android.apk",
		"apps/lab-ios.app",
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("merged config missing %q:\n%s", want, config)
		}
	}
	assertLabConfigPlatforms(t, merged, map[string]labConfigPlatformFields{
		"android": {AppID: "dev.vilox.fixture", Artifact: "apps/lab-android.apk"},
		"ios":     {AppID: "dev.vilox.fixture", Artifact: "apps/lab-ios.app"},
	})
}

func TestMergeLabConfigCreatesAppWithValidSeparators(t *testing.T) {
	existing := []byte(`import { defineConfig } from '@vilox/test';

// keep header
export default defineConfig({
  run: { timeoutMs: 4321, note: 'a, b } // text' },
});
`)
	android := labInstalledPlatform{AppID: "dev.vilox.fixture", Artifact: "apps/legacy-android.apk"}
	ios := labInstalledPlatform{AppID: "dev.vilox.fixture", Artifact: "apps/lab-ios.app"}
	entries := map[string]labInstalledPlatform{"android": android, "ios": ios}
	prepared := []labPreparedPlatform{
		{platform: "android", entry: android},
		{platform: "ios", entry: ios},
	}

	merged, changed, err := mergeLabConfig(existing, entries, prepared)
	if err != nil {
		t.Fatalf("mergeLabConfig: %v", err)
	}
	if !changed {
		t.Fatal("mergeLabConfig reported no change")
	}
	config := string(merged)
	if !strings.Contains(config, "// keep header") ||
		!strings.Contains(config, "run: { timeoutMs: 4321, note: 'a, b } // text' },") {
		t.Fatalf("existing outer config was not preserved:\n%s", config)
	}
	assertLabConfigPlatforms(t, merged, map[string]labConfigPlatformFields{
		"android": {AppID: "dev.vilox.fixture", Artifact: "apps/legacy-android.apk"},
		"ios":     {AppID: "dev.vilox.fixture", Artifact: "apps/lab-ios.app"},
	})
}

func TestMergeLabConfigUsesLastDuplicateProperty(t *testing.T) {
	existing := []byte(`import { defineConfig } from '@vilox/test';

export default defineConfig({
  app: {
    android: { id: 'dev.vilox.fixture', artifact: { simulator: 'apps/first.apk' } },
    android: {
      id: 'dev.vilox.fixture',
      id: 'com.wrong.app',
      artifact: { simulator: 'apps/second.apk', simulator: 'apps/old.apk' },
    },
  },
});
`)
	fixed := labInstalledPlatform{AppID: "dev.vilox.fixture", Artifact: "apps/fixed.apk"}
	entries := map[string]labInstalledPlatform{"android": fixed}
	prepared := []labPreparedPlatform{{platform: "android", entry: fixed}}

	merged, changed, err := mergeLabConfig(existing, entries, prepared)
	if err != nil {
		t.Fatalf("mergeLabConfig: %v", err)
	}
	if !changed {
		t.Fatal("mergeLabConfig reported no change")
	}
	config := string(merged)
	for _, gone := range []string{"apps/old.apk", "com.wrong.app"} {
		if strings.Contains(config, gone) {
			t.Fatalf("ineffective duplicate value %q remains:\n%s", gone, config)
		}
	}
	if strings.Count(config, "apps/first.apk") != 1 ||
		strings.Count(config, "apps/second.apk") != 1 ||
		strings.Count(config, "apps/fixed.apk") != 1 {
		t.Fatalf("unexpected duplicate property rewrite:\n%s", config)
	}
	assertLabConfigPlatforms(t, merged, map[string]labConfigPlatformFields{
		"android": {AppID: "dev.vilox.fixture", Artifact: "apps/fixed.apk"},
	})
}

func TestMergeLabConfigIgnoresNestedIDConstant(t *testing.T) {
	existing := []byte(`import { defineConfig } from '@vilox/test';

const helper = () => {
  const id = 'dev.vilox.fixture';
  return id;
};

export default defineConfig({
  app: {
    android: { id: 'dev.vilox.fixture', artifact: 'apps/android.apk' },
  },
});
`)
	ios := labInstalledPlatform{AppID: "dev.vilox.fixture", Artifact: "apps/ios.app"}
	entries := map[string]labInstalledPlatform{
		"android": {AppID: "dev.vilox.fixture", Artifact: "apps/android.apk"},
		"ios":     ios,
	}
	prepared := []labPreparedPlatform{{
		platform:    "ios",
		entry:       ios,
		configBlock: "ios: { id, artifact: { simulator: 'apps/ios.app' } }",
	}}

	merged, changed, err := mergeLabConfig(existing, entries, prepared)
	if err != nil {
		t.Fatalf("mergeLabConfig: %v", err)
	}
	if !changed {
		t.Fatal("mergeLabConfig reported no change")
	}
	config := string(merged)
	if strings.Contains(config, "ios: { id,") {
		t.Fatalf("merge used nested id constant as a module binding:\n%s", config)
	}
	if !strings.Contains(config, "ios: { id: 'dev.vilox.fixture',") {
		t.Fatalf("merge did not materialize ios app id:\n%s", config)
	}
	if !strings.Contains(config, "artifact: 'apps/android.apk'") {
		t.Fatalf("merge rewrote an unprepared string artifact:\n%s", config)
	}
	assertLabConfigPlatforms(t, merged, map[string]labConfigPlatformFields{
		"android": {AppID: "dev.vilox.fixture", Artifact: "apps/android.apk"},
		"ios":     {AppID: "dev.vilox.fixture", Artifact: "apps/ios.app"},
	})
}

func TestMergeLabConfigPrefersExportedConfigOverHelperCall(t *testing.T) {
	existing := []byte(`import { defineConfig } from '@vilox/test';

const id = 'dev.vilox.fixture';

const preview = defineConfig({
  app: {
    android: { id: 'com.preview.app', artifact: { simulator: 'apps/preview.apk' } },
  },
});

export default defineConfig({
  app: {
    android: { id, artifact: { simulator: 'apps/android.apk' } } // keep exported comment
  },
});
`)
	ios := labInstalledPlatform{AppID: "dev.vilox.fixture", Artifact: "apps/ios.app"}
	entries := map[string]labInstalledPlatform{
		"android": {AppID: "dev.vilox.fixture", Artifact: "apps/android.apk"},
		"ios":     ios,
	}
	prepared := []labPreparedPlatform{{
		platform:    "ios",
		entry:       ios,
		configBlock: "ios: { id, artifact: { simulator: 'apps/ios.app' } }",
	}}

	merged, changed, err := mergeLabConfig(existing, entries, prepared)
	if err != nil {
		t.Fatalf("mergeLabConfig: %v", err)
	}
	if !changed {
		t.Fatal("mergeLabConfig reported no change")
	}
	config := string(merged)
	previewStart := strings.Index(config, "const preview = defineConfig(")
	exportStart := strings.Index(config, "export default defineConfig(")
	if previewStart < 0 || exportStart < 0 || previewStart >= exportStart {
		t.Fatalf("unexpected config layout:\n%s", config)
	}
	if strings.Contains(config[previewStart:exportStart], "ios:") {
		t.Fatalf("helper defineConfig was edited instead of export default:\n%s", config)
	}
	if !strings.Contains(config[exportStart:], "ios:") ||
		!strings.Contains(config[exportStart:], "// keep exported comment") {
		t.Fatalf("exported config was not updated in place:\n%s", config)
	}
	assertLabConfigPlatforms(t, merged, map[string]labConfigPlatformFields{
		"android": {AppID: "dev.vilox.fixture", Artifact: "apps/android.apk"},
		"ios":     {AppID: "dev.vilox.fixture", Artifact: "apps/ios.app"},
	})
}

func TestLabInstallRepairsExistingPlatformConfigAndPreservesUserData(t *testing.T) {
	release := newLabTestRelease(t, "1.0.0", labTestArchiveSpec{
		platform: "android",
		appID:    "dev.vilox.fixture",
		artifact: "apps/lab-android.apk",
	})
	server := newLabTestServer(t)
	customExample := []byte(`{
  "name": "Custom Lab",
  "case": "cases/first-run.vilox.ts",
  "note": "keep",
  "apps": { "android": "dev.vilox.fixture" }
}
`)
	customConfig := []byte(`import { defineConfig } from '@vilox/test';

const id = 'dev.vilox.fixture';

export default defineConfig({
  app: {
    // keep platform comment
    android: {
      id,
      artifact: { simulator: 'apps/existing-android.apk' },
      webviewPort: 9333,
    },
  },
});
`)
	customCase := []byte("// custom case\n")
	record := testLabInstallRecord("1.0.0", "android")
	workspace := seedLabWorkspace(t, server, labApplicationID, map[string]string{
		"android":           "dev.vilox.fixture",
		"android:simulator": "com.example.sim",
	}, map[string][]byte{
		labExampleManifest: customExample,
		labExampleConfig:   customConfig,
		labExampleCase:     customCase,
	}, &record)
	oldCase := setOldFileModTime(t, labExampleCase, workspace.Root)

	result := labInstallViaDispatch(t, server, workspace.WorkspaceID, map[string]any{
		"platforms": []string{"android"},
	})
	if got := strings.Join(release.archiveRequests(), ","); got != "android.tar.gz" {
		t.Fatalf("repair downloaded %s, want android.tar.gz", got)
	}
	if result.Version != "1.0.0" || strings.Join(result.Platforms, ",") != "android" {
		t.Fatalf("repair result = %#v", result)
	}
	assertFileUnchanged(t, labExampleCase, workspace.Root, customCase, oldCase)

	configRaw, err := os.ReadFile(filepath.Join(workspace.Root, labExampleConfig))
	if err != nil {
		t.Fatalf("read repaired config: %v", err)
	}
	config := string(configRaw)
	for _, want := range []string{"// keep platform comment", "webviewPort: 9333", "apps/lab-android.apk"} {
		if !strings.Contains(config, want) {
			t.Fatalf("repaired config missing %q:\n%s", want, config)
		}
	}
	if strings.Contains(config, "apps/existing-android.apk") {
		t.Fatalf("repaired config kept stale artifact path:\n%s", config)
	}
	assertLabConfigPlatforms(t, configRaw, map[string]labConfigPlatformFields{
		"android": {AppID: "dev.vilox.fixture", Artifact: "apps/lab-android.apk"},
	})

	exampleRaw, err := os.ReadFile(filepath.Join(workspace.Root, labExampleManifest))
	if err != nil {
		t.Fatalf("read merged example: %v", err)
	}
	if !strings.Contains(string(exampleRaw), `"Custom Lab"`) ||
		!strings.Contains(string(exampleRaw), `"note": "keep"`) {
		t.Fatalf("example user fields lost:\n%s", exampleRaw)
	}
	if result.Workspace.Apps["android"] != "dev.vilox.fixture" ||
		result.Workspace.Apps["android:simulator"] != "com.example.sim" {
		t.Fatalf("workspace apps changed unexpectedly: %#v", result.Workspace.Apps)
	}
	updatedRecord, found, err := readLabInstallRecord(workspace.Root)
	if err != nil || !found ||
		updatedRecord.Platforms["android"].Artifact != "apps/lab-android.apk" {
		t.Fatalf("updated record: found=%v record=%#v err=%v", found, updatedRecord, err)
	}
}

func TestLabInstallLegacyConfigWithoutAppBuildsParseableConfig(t *testing.T) {
	release := newLabTestRelease(t, "1.1.0", labTestArchiveSpec{
		platform: "ios",
		appID:    "dev.vilox.fixture",
		artifact: "apps/lab-ios.app",
	})
	server := newLabTestServer(t)
	existingArtifact := []byte("legacy android artifact")
	customConfig := []byte(`import { defineConfig } from '@vilox/test';

const id = 'dev.vilox.fixture';

// keep outer config
export default defineConfig({
  run: { timeoutMs: 7654, note: 'keep, } text' },
});
`)
	customCase := []byte("// legacy case\n")
	workspace := seedLabWorkspace(t, server, labApplicationID, map[string]string{
		"android": "dev.vilox.fixture",
	}, map[string][]byte{
		"apps/legacy-android.apk": existingArtifact,
		labExampleManifest:        []byte(`{"name":"Legacy Lab","case":"cases/first-run.vilox.ts","apps":{"android":"dev.vilox.fixture"}}`),
		labExampleConfig:          customConfig,
		labExampleCase:            customCase,
	}, nil)
	oldArtifact := setOldFileModTime(t, "apps/legacy-android.apk", workspace.Root)
	oldCase := setOldFileModTime(t, labExampleCase, workspace.Root)

	result := labInstallViaDispatch(t, server, workspace.WorkspaceID, map[string]any{
		"platforms": []string{"ios"},
	})
	if got := strings.Join(release.archiveRequests(), ","); got != "ios.tar.gz" {
		t.Fatalf("legacy add downloaded %s, want only ios.tar.gz", got)
	}
	if result.Version != "" || result.Tag != "" {
		t.Fatalf("legacy add reported fabricated version %q / %q", result.Version, result.Tag)
	}
	if _, err := os.Stat(filepath.Join(workspace.Root, filepath.FromSlash(labInstallRecordPath))); !os.IsNotExist(err) {
		t.Fatalf("legacy add fabricated install record: %v", err)
	}
	assertFileUnchanged(t, "apps/legacy-android.apk", workspace.Root, existingArtifact, oldArtifact)
	assertFileUnchanged(t, labExampleCase, workspace.Root, customCase, oldCase)

	configRaw, err := os.ReadFile(filepath.Join(workspace.Root, labExampleConfig))
	if err != nil {
		t.Fatalf("read merged config: %v", err)
	}
	config := string(configRaw)
	if !strings.Contains(config, "// keep outer config") ||
		!strings.Contains(config, "timeoutMs: 7654") ||
		!strings.Contains(config, "note: 'keep, } text'") {
		t.Fatalf("outer config fields or comments lost:\n%s", config)
	}
	assertLabConfigPlatforms(t, configRaw, map[string]labConfigPlatformFields{
		"android": {AppID: "dev.vilox.fixture", Artifact: "apps/legacy-android.apk"},
		"ios":     {AppID: "dev.vilox.fixture", Artifact: "apps/lab-ios.app"},
	})

	exampleRaw, err := os.ReadFile(filepath.Join(workspace.Root, labExampleManifest))
	if err != nil {
		t.Fatalf("read merged example: %v", err)
	}
	if !bytes.Contains(exampleRaw, []byte(`"ios": "dev.vilox.fixture"`)) {
		t.Fatalf("legacy example not merged:\n%s", exampleRaw)
	}
}

func TestLabTSScannerSkipsRegularExpressionLiterals(t *testing.T) {
	expressionCases := []struct {
		name    string
		src     string
		wantErr bool
	}{
		{
			name: "comma in regex",
			src:  "/a,b/, next: true",
		},
		{
			name: "brace in regex",
			src:  "/}/, next: true",
		},
		{
			name: "character class and escapes",
			src:  `/[a,b}\]\/\\]/, next: true`,
		},
		{
			name: "slash and brace in character class",
			src:  `/[a/b]\/,}/, next: true`,
		},
		{
			name: "quotes and comment markers in regex",
			src:  "/['\"`}]\\/\\/\\*/, next: true",
		},
		{
			name: "division",
			src:  "10 / 2, next: true",
		},
		{
			name: "division after grouped expression",
			src:  "(10 + 2) / 3, next: true",
		},
		{
			name: "division after call",
			src:  "value.trim() / 2, next: true",
		},
		{
			name: "division after property named like keyword",
			src:  "obj.return / 2, next: true",
		},
		{
			name: "division after postfix increment",
			src:  "value++ / 2, next: true",
		},
		{
			name: "regex after control paren and return",
			src:  "(value) => { if (value) /}/.test(value); return /a,b/.test(value); }, next: true",
		},
		{
			name: "ternary regexes",
			src:  "condition ? /a,b/ : /}/, next: true",
		},
		{
			name: "division followed by regex",
			src:  "target / /a,b/, next: true",
		},
		{
			name:    "missing closing slash",
			src:     "/a,b",
			wantErr: true,
		},
		{
			name:    "unterminated character class",
			src:     "/[abc/",
			wantErr: true,
		},
		{
			name:    "escaped trailing backslash",
			src:     "/abc\\",
			wantErr: true,
		},
		{
			name:    "line break in regex",
			src:     "/abc\ndef",
			wantErr: true,
		},
	}
	for _, tc := range expressionCases {
		t.Run("expression/"+tc.name, func(t *testing.T) {
			wantEnd := len(tc.src)
			if !tc.wantErr {
				wantEnd = strings.Index(tc.src, ", next: true")
				if wantEnd < 0 {
					t.Fatalf("test input lacks sentinel: %q", tc.src)
				}
			}
			got, err := scanLabTSExpressionEnd([]byte(tc.src), 0, len(tc.src))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("scanLabTSExpressionEnd(%q) = %d, nil; want error", tc.src, got)
				}
				return
			}
			if err != nil || got != wantEnd {
				t.Fatalf("scanLabTSExpressionEnd(%q) = %d, %v; want %d, nil", tc.src, got, err, wantEnd)
			}
		})
	}

	delimiterCases := []struct {
		name    string
		src     string
		wantErr bool
	}{
		{
			name: "nested delimiters and regex literals",
			src: `{
  pattern: /}/,
  list: [/a,b/, /[},]\/\\/g],
  nested: { value: /['"}]/, division: (10 + 2) / 3 },
  text: 'not } a comment',
  // comment }
}`,
		},
		{
			name: "slash and brace in character class",
			src:  `{ pattern: /[a/b]\/,}/, value: 1 }`,
		},
		{
			name:    "missing closing slash",
			src:     `{ pattern: /abc, value: 1 }`,
			wantErr: true,
		},
		{
			name:    "unterminated character class",
			src:     `{ pattern: /[a/b/, value: 1 }`,
			wantErr: true,
		},
	}
	for _, tc := range delimiterCases {
		t.Run("delimiter/"+tc.name, func(t *testing.T) {
			want := -1
			if !tc.wantErr {
				want = strings.LastIndex(tc.src, "}")
			}
			got, err := matchingLabTSDelimiter([]byte(tc.src), 0, len(tc.src))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("matchingLabTSDelimiter(%q) = %d, nil; want error", tc.src, got)
				}
				return
			}
			if err != nil || got != want {
				t.Fatalf("matchingLabTSDelimiter(%q) = %d, %v; want %d, nil", tc.src, got, err, want)
			}
		})
	}
}

func TestMergeLabConfigPreservesRegularExpressionLiterals(t *testing.T) {
	backtick := "`"
	existing := []byte(`import { defineConfig } from '@vilox/test';

const quoted = /['"` + backtick + `}]/;
const nested = /[a-z,\\/{}]/gi;
const id = 'dev.vilox.fixture';
const kept = 'string with , } // still text';
const template = ` + backtick + `template with , } and // text` + backtick + `;

export default defineConfig({
  run: {
    include: /a,b/,
    closingBrace: /}/,
    characterClass: /[},]\/\\/g,
    escaped: /a\/b, c\\d/i,
    quotes: /['"` + backtick + `}]/,
    division: (10 + 2) / 3,
    matcher: (value) => {
      if (value) return /}/.test(value);
      return /a,b/.test(value);
    },
    // comment with /}/ and ,
    /* block comment with /a,b/ and } */
  },
  app: {
    android: { id, artifact: { simulator: 'apps/old-android.apk' } },
  },
});
`)
	android := labInstalledPlatform{AppID: "dev.vilox.fixture", Artifact: "apps/old-android.apk"}
	ios := labInstalledPlatform{AppID: "dev.vilox.fixture", Artifact: "apps/ios.app"}
	entries := map[string]labInstalledPlatform{"android": android, "ios": ios}
	prepared := []labPreparedPlatform{{
		platform:    "ios",
		entry:       ios,
		configBlock: "ios: { id, artifact: { simulator: 'apps/ios.app' } }",
	}}

	merged, changed, err := mergeLabConfig(existing, entries, prepared)
	if err != nil {
		t.Fatalf("mergeLabConfig: %v", err)
	}
	if !changed {
		t.Fatal("mergeLabConfig reported no change")
	}
	config := string(merged)
	for _, want := range []string{
		`const quoted = /['"` + backtick + `}]/;`,
		`const nested = /[a-z,\\/{}]/gi;`,
		`const kept = 'string with , } // still text';`,
		`const template = ` + backtick + `template with , } and // text` + backtick + `;`,
		`include: /a,b/,`,
		`closingBrace: /}/,`,
		`characterClass: /[},]\/\\/g,`,
		`escaped: /a\/b, c\\d/i,`,
		`quotes: /['"` + backtick + `}]/,`,
		`division: (10 + 2) / 3,`,
		`if (value) return /}/.test(value);`,
		`return /a,b/.test(value);`,
		`// comment with /}/ and ,`,
		`/* block comment with /a,b/ and } */`,
		`android: { id, artifact: { simulator: 'apps/old-android.apk' } },`,
		`ios: { id, artifact: { simulator: 'apps/ios.app' } },`,
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("merged config missing %q:\n%s", want, config)
		}
	}
	assertLabConfigPlatforms(t, merged, map[string]labConfigPlatformFields{
		"android": {AppID: "dev.vilox.fixture", Artifact: "apps/old-android.apk"},
		"ios":     {AppID: "dev.vilox.fixture", Artifact: "apps/ios.app"},
	})
}

func TestMergeLabConfigRejectsUnterminatedRegexLiterals(t *testing.T) {
	entry := labInstalledPlatform{AppID: "dev.vilox.fixture", Artifact: "apps/lab-android.apk"}
	entries := map[string]labInstalledPlatform{"android": entry}
	prepared := []labPreparedPlatform{{platform: "android", entry: entry}}
	cases := []struct {
		name   string
		config string
	}{
		{
			name: "missing closing slash",
			config: `import { defineConfig } from '@vilox/test';

const id = 'dev.vilox.fixture';

export default defineConfig({
  run: { include: /a,b },
  app: {},
});
`,
		},
		{
			name: "unterminated character class",
			config: `import { defineConfig } from '@vilox/test';

const id = 'dev.vilox.fixture';

export default defineConfig({
  run: { include: /[a,b/ },
  app: {},
});
`,
		},
		{
			name:   "escaped trailing backslash",
			config: "import { defineConfig } from '@vilox/test';\n\nconst id = 'dev.vilox.fixture';\n\nexport default defineConfig({\n  run: { include: /a,b\\ },\n  app: {},\n});\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			merged, changed, err := mergeLabConfig([]byte(tc.config), entries, prepared)
			if err == nil {
				t.Fatalf("mergeLabConfig accepted unterminated regex:\n%s", tc.config)
			}
			if changed || merged != nil {
				t.Fatalf("mergeLabConfig returned changed=%v merged=%q on error", changed, merged)
			}
			if !strings.Contains(err.Error(), "LAB_CONFIG_INVALID") || !strings.Contains(err.Error(), "unterminated") {
				t.Fatalf("mergeLabConfig error = %v, want LAB_CONFIG_INVALID with unterminated regex", err)
			}
		})
	}
}
