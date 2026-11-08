// Package gradationair imports legacy source once. It is never an execution runtime.
package gradationair

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

//go:embed convert.py
var converter string

var ErrPythonRequired = errors.New("MIGRATION_PYTHON3_REQUIRED")

type Options struct {
	Sources                              []string
	Destination, DataDirectory, Platform string
}
type Diagnostic struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Severity string `json:"severity"`
	Source   string `json:"source"`
}
type Test struct {
	Name              string             `json:"name"`
	Registration      string             `json:"registration"`
	RegistrationFile  string             `json:"registrationFile"`
	Line              int                `json:"line"`
	ReviewRequired    bool               `json:"reviewRequired"`
	EndLine           int                `json:"endLine"`
	Platform          string             `json:"platform"`
	Requirement       string             `json:"requirement"`
	Decorators        []Evidence         `json:"decorators"`
	Parameters        []Evidence         `json:"parameters"`
	Expectations      []Evidence         `json:"expectations"`
	DataExpressions   []Evidence         `json:"dataExpressions"`
	Calls             []Evidence         `json:"calls"`
	Dependencies      []Evidence         `json:"dependencies"`
	Attachments       []Evidence         `json:"attachments"`
	ResponseRewriters []ResponseRewriter `json:"responseRewriters"`
}

// ResponseRewriter joins a source registration to its callback and data without
// treating a response-body file as a complete HTTP/gRPC response.
type ResponseRewriter struct {
	File           string         `json:"file"`
	Line           int            `json:"line"`
	EndLine        int            `json:"endLine"`
	Source         string         `json:"source"`
	Endpoint       string         `json:"endpoint"`
	Owner          string         `json:"owner"`
	Callback       string         `json:"callback"`
	CallbackSource *Evidence      `json:"callbackSource,omitempty"`
	Match          *ResponseMatch `json:"match,omitempty"`
	ResponseMode   string         `json:"responseMode"`
	MetadataReturn string         `json:"metadataReturn"`
	DataSources    []Evidence     `json:"dataSources"`
	FinalData      *Asset         `json:"finalData,omitempty"`
	BindingStatus  string         `json:"bindingStatus"`
}
type ResponseMatch struct {
	Host  string              `json:"host"`
	Path  string              `json:"path"`
	Query map[string][]string `json:"query"`
}

// Evidence retains Python source expressions without claiming they are an
// executable TypeScript contract. Attachment status describes preservation only.
type Evidence struct {
	File      string `json:"file"`
	Line      int    `json:"line"`
	EndLine   int    `json:"endLine"`
	Source    string `json:"source"`
	Name      string `json:"name,omitempty"`
	Target    string `json:"target,omitempty"`
	Reference string `json:"reference,omitempty"`
	Owner     string `json:"owner,omitempty"`
	Resolved  string `json:"resolved,omitempty"`
	Candidate string `json:"candidate,omitempty"`
	Path      string `json:"path,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Status    string `json:"status,omitempty"`
}
type File struct {
	File        string       `json:"file"`
	Output      string       `json:"output"`
	Source      string       `json:"source,omitempty"`
	Tests       []Test       `json:"tests"`
	Diagnostics []Diagnostic `json:"diagnostics"`
	Original    string       `json:"original"`
	SHA256      string       `json:"sha256"`
	SourceRoot  string       `json:"sourceRoot"`
	Contexts    []Original   `json:"contexts"`
	Imports     []Evidence   `json:"imports"`
}
type Original struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}
type Asset struct {
	Source         string   `json:"source"`
	Path           string   `json:"path"`
	SHA256         string   `json:"sha256"`
	TestCandidates []string `json:"testCandidates"`
	Qualification  string   `json:"qualification"`
	Platform       string   `json:"platform,omitempty"`
	SourceModule   string   `json:"sourceModule,omitempty"`
	MockStatus     string   `json:"mockStatus"`
}
type Report struct {
	Format         string  `json:"format"`
	Files          []File  `json:"files"`
	Assets         []Asset `json:"assets"`
	ReviewRequired bool    `json:"reviewRequired"`
	Python         string  `json:"python"`
}

func Convert(ctx context.Context, options Options) (Report, error) {
	report := Report{Format: "vilox.gradation-air-import/v1", Files: []File{}, Assets: []Asset{}}
	if len(options.Sources) == 0 || options.Destination == "" {
		return report, errors.New("migration requires source files and a new --output directory")
	}
	if options.Platform != "" && options.Platform != "android" && options.Platform != "ios" && options.Platform != "harmony" {
		return report, errors.New("--platform must be android, ios or harmony")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		return report, fmt.Errorf("%w: Python 3.8+ is required only for this one-time AST import", ErrPythonRequired)
	}
	report.Python = python
	type source struct {
		Path     string   `json:"path"`
		Source   string   `json:"source"`
		Platform string   `json:"platform,omitempty"`
		Contexts []string `json:"contexts,omitempty"`
	}
	request := struct {
		Sources []source `json:"sources"`
	}{Sources: []source{}}
	outputs := map[string]bool{}
	sourceRoots := map[string]string{}
	snapshots := map[string][]byte{}
	for _, path := range options.Sources {
		if strings.ToLower(filepath.Ext(path)) != ".py" {
			return report, fmt.Errorf("migration source must be Python: %s", path)
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			return report, err
		}
		body, err := os.ReadFile(absolute)
		if err != nil {
			return report, err
		}
		if !utf8.Valid(body) {
			return report, fmt.Errorf("migration source must be UTF-8; original encoding requires explicit review: %s", path)
		}
		snapshots[absolute] = body
		name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)) + ".vilox.ts"
		if outputs[name] {
			return report, fmt.Errorf("source output collision: %s", name)
		}
		outputs[name] = true
		platform := options.Platform
		if platform == "" {
			for _, part := range regexp.MustCompile(`[/_.\-]+`).Split(strings.ToLower(filepath.ToSlash(path)), -1) {
				if part == "android" || part == "ios" || part == "harmony" {
					platform = part
				}
			}
		}
		contexts := []string{}
		sourceRoots[absolute] = filepath.Dir(absolute)
		for directory := filepath.Dir(absolute); ; directory = filepath.Dir(directory) {
			conftest := filepath.Join(directory, "conftest.py")
			if info, err := os.Stat(conftest); err == nil && info.Mode().IsRegular() {
				contexts = append(contexts, conftest)
				contextBody, readErr := os.ReadFile(conftest)
				if readErr != nil {
					return report, readErr
				}
				snapshots[conftest] = contextBody
			} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return report, err
			}
			if _, err := os.Stat(filepath.Join(directory, ".git")); err == nil {
				sourceRoots[absolute] = directory
				break
			} else if !errors.Is(err, fs.ErrNotExist) {
				return report, err
			}
			if parent := filepath.Dir(directory); parent == directory {
				break
			}
		}
		request.Sources = append(request.Sources, source{absolute, string(body), platform, contexts})
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return report, err
	}
	command := exec.CommandContext(ctx, python, "-I", "-c", converter)
	command.Stdin = bytes.NewReader(encoded)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	body, err := command.Output()
	if err != nil {
		return report, fmt.Errorf("AST_CONVERSION_FAILED: %w: %s", err, stderr.String())
	}
	var converted struct {
		Files            []File `json:"files"`
		EnvironmentError string `json:"environmentError"`
	}
	if err = json.Unmarshal(body, &converted); err != nil {
		return report, err
	}
	if converted.EnvironmentError != "" {
		return report, fmt.Errorf("%w: %s", ErrPythonRequired, converted.EnvironmentError)
	}
	destination, err := filepath.Abs(options.Destination)
	if err != nil {
		return report, err
	}
	if options.DataDirectory != "" {
		dataRoot, err := filepath.Abs(options.DataDirectory)
		if err != nil {
			return report, err
		}
		relative, err := filepath.Rel(dataRoot, destination)
		if err != nil {
			return report, err
		}
		if relative == "." || relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return report, errors.New("migration output must be outside the final JSON directory")
		}
	}
	if err = os.Mkdir(destination, 0700); err != nil {
		return report, err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(destination)
		}
	}()
	preserve := func(source string, body []byte) (Original, error) {
		sum := sha256.Sum256(body)
		hash := hex.EncodeToString(sum[:])
		relative := filepath.Join("originals", hash, filepath.Base(source))
		target := filepath.Join(destination, relative)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return Original{}, err
		}
		if err := os.WriteFile(target, body, 0600); err != nil {
			return Original{}, err
		}
		return Original{Source: source, Path: filepath.ToSlash(relative), SHA256: hash}, nil
	}
	for _, file := range converted.Files {
		original, err := preserve(file.File, snapshots[file.File])
		if err != nil {
			return report, err
		}
		file.Original, file.SHA256, file.SourceRoot = original.Path, original.SHA256, sourceRoots[file.File]
		file.Contexts = []Original{}
		for _, input := range request.Sources {
			if input.Path != file.File {
				continue
			}
			for _, contextPath := range input.Contexts {
				original, err := preserve(contextPath, snapshots[contextPath])
				if err != nil {
					return report, err
				}
				file.Contexts = append(file.Contexts, original)
			}
		}
		for index := range file.Imports {
			item := &file.Imports[index]
			// Resolve repository-local modules only. Installed Python dependencies
			// are recorded, never imported or vendored into the TypeScript asset.
			base := file.SourceRoot
			if item.Reference != "" {
				base = filepath.Dir(file.File)
				for level := 1; level < len(item.Reference); level++ {
					base = filepath.Dir(base)
				}
			}
			item.Status = "not-local"
			for _, module := range []string{item.Target, item.Name} {
				if module == "" {
					continue
				}
				modulePath := filepath.Join(base, filepath.FromSlash(strings.ReplaceAll(strings.TrimPrefix(module, "."), ".", "/")))
				for _, path := range []string{modulePath + ".py", filepath.Join(modulePath, "__init__.py")} {
					body, readErr := os.ReadFile(path)
					if errors.Is(readErr, fs.ErrNotExist) {
						continue
					}
					if readErr != nil {
						return report, readErr
					}
					original, err := preserve(path, body)
					if err != nil {
						return report, err
					}
					item.Resolved, item.Path, item.SHA256, item.Status = path, original.Path, original.SHA256, "preserved"
					break
				}
				if item.Status == "preserved" {
					break
				}
			}
		}
		for testIndex := range file.Tests {
			file.Tests[testIndex].RegistrationFile = strings.TrimSuffix(filepath.Base(file.Tests[testIndex].RegistrationFile), ".py") + ".vilox.ts"
			for index := range file.Tests[testIndex].Attachments {
				attachment := &file.Tests[testIndex].Attachments[index]
				path := attachment.Reference
				if !filepath.IsAbs(path) {
					path = filepath.Join(file.SourceRoot, path)
				}
				attachment.Candidate = filepath.Clean(path)
				body, readErr := os.ReadFile(path)
				if errors.Is(readErr, fs.ErrNotExist) {
					// A helper can resolve a template relative to its own directory.
					// Absence at the repository root does not prove a missing file.
					attachment.Status = "unresolved"
					continue
				}
				if readErr != nil {
					return report, readErr
				}
				original, err := preserve(path, body)
				if err != nil {
					return report, err
				}
				attachment.Resolved, attachment.Path, attachment.SHA256, attachment.Status = path, original.Path, original.SHA256, "preserved"
			}
		}
		file.Output = strings.TrimSuffix(filepath.Base(file.File), filepath.Ext(file.File)) + ".vilox.ts"
		for _, test := range file.Tests {
			report.ReviewRequired = report.ReviewRequired || test.ReviewRequired
		}
		for _, diagnostic := range file.Diagnostics {
			report.ReviewRequired = report.ReviewRequired || diagnostic.Severity == "error"
		}
		report.Files = append(report.Files, file)
	}
	if options.DataDirectory != "" {
		dataRoot, err := filepath.Abs(options.DataDirectory)
		if err != nil {
			return report, err
		}
		err = filepath.WalkDir(dataRoot, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("migration data symlink is not a final JSON asset: %s", path)
			}
			if entry.IsDir() {
				return nil
			}
			if strings.ToLower(filepath.Ext(path)) != ".json" {
				return nil
			}
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			var value any
			if json.Unmarshal(body, &value) != nil {
				return fmt.Errorf("invalid final JSON: %s", path)
			}
			relative, err := filepath.Rel(dataRoot, path)
			if err != nil {
				return err
			}
			target := filepath.Join("data", relative)
			if err = os.MkdirAll(filepath.Dir(filepath.Join(destination, target)), 0700); err != nil {
				return err
			}
			if err = os.WriteFile(filepath.Join(destination, target), body, 0600); err != nil {
				return err
			}
			sum := sha256.Sum256(body)
			candidates := []string{}
			stem := strings.TrimSuffix(filepath.Base(path), ".json")
			modules, platforms := map[string]bool{}, map[string]bool{}
			for _, component := range strings.Split(filepath.ToSlash(filepath.Dir(relative)), "/") {
				for _, file := range report.Files {
					module := strings.TrimSuffix(filepath.Base(file.File), filepath.Ext(file.File))
					if component == module {
						modules[module] = true
					}
				}
				value := strings.ToLower(component)
				if value == "android" || value == "ios" || value == "harmony" {
					platforms[value] = true
				}
			}
			asset := Asset{Source: path, Path: filepath.ToSlash(target), SHA256: hex.EncodeToString(sum[:]), Qualification: "name-only", MockStatus: "unbound"}
			for platform := range platforms {
				asset.Platform = platform
			}
			for module := range modules {
				asset.SourceModule = module
			}
			for _, file := range report.Files {
				module := strings.TrimSuffix(filepath.Base(file.File), filepath.Ext(file.File))
				if len(modules) > 0 && !modules[module] || len(modules) > 1 || len(platforms) > 1 {
					continue
				}
				for _, test := range file.Tests {
					if len(platforms) == 1 && test.Platform != asset.Platform {
						continue
					}
					if stem == test.Name || strings.HasPrefix(stem, test.Name+"__") {
						candidates = append(candidates, test.RegistrationFile+":"+test.Registration)
					}
				}
			}
			switch {
			case len(modules) > 1 || len(platforms) > 1:
				asset.Qualification = "conflicting-directories"
				asset.Platform, asset.SourceModule = "", ""
			case len(candidates) == 0:
				asset.Qualification = "unmatched"
			case len(candidates) > 1:
				asset.Qualification = "ambiguous"
			case len(modules) == 1:
				asset.Qualification = "source-directory"
			case len(platforms) == 1:
				asset.Qualification = "platform-directory"
			}
			asset.TestCandidates = candidates
			report.Assets = append(report.Assets, asset)
			return nil
		})
		if err != nil {
			return report, err
		}
	}
	for fileIndex := range report.Files {
		file := &report.Files[fileIndex]
		for testIndex := range file.Tests {
			test := &file.Tests[testIndex]
			candidate := test.RegistrationFile + ":" + test.Registration
			var finalData []Asset
			for _, asset := range report.Assets {
				if len(asset.TestCandidates) == 1 && asset.TestCandidates[0] == candidate && (asset.Qualification == "source-directory" || asset.Qualification == "platform-directory") {
					finalData = append(finalData, asset)
				}
			}
			for bindingIndex := range test.ResponseRewriters {
				binding := &test.ResponseRewriters[bindingIndex]
				binding.BindingStatus = "review-required"
				for dataIndex := range binding.DataSources {
					data := &binding.DataSources[dataIndex]
					for _, attachment := range test.Attachments {
						if attachment.Reference == data.Reference && attachment.Status == "preserved" {
							data.Resolved, data.Path, data.SHA256, data.Status = attachment.Resolved, attachment.Path, attachment.SHA256, attachment.Status
							break
						}
					}
				}
				if len(test.ResponseRewriters) != 1 || len(finalData) > 1 {
					binding.BindingStatus = "ambiguous-final-data"
				} else if len(finalData) == 0 {
					binding.BindingStatus = "missing-final-data"
				} else if binding.Match != nil && binding.ResponseMode == "replace" && len(binding.DataSources) == 1 {
					binding.FinalData = &finalData[0]
					binding.BindingStatus = "source-linked-response-required"
				}
			}
		}
		if file.Source != "" {
			bindings := make(map[string]any)
			for _, test := range file.Tests {
				if len(test.ResponseRewriters) != 0 {
					responses := make([]map[string]any, 0, len(test.ResponseRewriters))
					for _, binding := range test.ResponseRewriters {
						response := map[string]any{
							"registrationLine": binding.Line, "callback": binding.Callback,
							"endpoint": binding.Endpoint, "match": binding.Match,
							"responseMode": binding.ResponseMode, "metadataReturn": binding.MetadataReturn,
							"dataSources": binding.DataSources, "finalData": binding.FinalData,
							"bindingStatus": binding.BindingStatus,
						}
						if binding.CallbackSource != nil {
							response["callbackLine"] = binding.CallbackSource.Line
						}
						responses = append(responses, response)
					}
					bindings[test.Registration] = map[string]any{"platform": test.Platform, "source": file.Original, "sourceSHA256": file.SHA256, "responses": responses}
				}
			}
			if len(bindings) != 0 {
				encoded, err := json.MarshalIndent(bindings, "", "  ")
				if err != nil {
					return report, err
				}
				file.Source += "\n// Source-linked response data; protocol and review gates remain explicit.\nexport const migrationResponses = " + string(encoded) + " as const;\n"
			}
			if err := os.WriteFile(filepath.Join(destination, file.Output), []byte(file.Source), 0600); err != nil {
				return report, err
			}
		}
		file.Source = ""
	}
	body, err = json.MarshalIndent(report, "", "  ")
	if err != nil {
		return report, err
	}
	if err = os.WriteFile(filepath.Join(destination, "migration.json"), append(body, '\n'), 0600); err != nil {
		return report, err
	}
	complete = true
	return report, nil
}
