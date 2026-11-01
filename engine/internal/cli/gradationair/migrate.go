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
	Name           string `json:"name"`
	Line           int    `json:"line"`
	ReviewRequired bool   `json:"reviewRequired"`
}
type File struct {
	File        string       `json:"file"`
	Output      string       `json:"output"`
	Source      string       `json:"source,omitempty"`
	Tests       []Test       `json:"tests"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}
type Asset struct {
	Source         string   `json:"source"`
	Path           string   `json:"path"`
	SHA256         string   `json:"sha256"`
	TestCandidates []string `json:"testCandidates"`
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
		for directory := filepath.Dir(absolute); ; directory = filepath.Dir(directory) {
			conftest := filepath.Join(directory, "conftest.py")
			if info, err := os.Stat(conftest); err == nil && info.Mode().IsRegular() {
				contexts = append(contexts, conftest)
			} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return report, err
			}
			if _, err := os.Stat(filepath.Join(directory, ".git")); err == nil {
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
	for _, file := range converted.Files {
		file.Output = strings.TrimSuffix(filepath.Base(file.File), filepath.Ext(file.File)) + ".vilox.ts"
		if file.Source != "" {
			if err = os.WriteFile(filepath.Join(destination, file.Output), []byte(file.Source), 0600); err != nil {
				return report, err
			}
		}
		file.Source = ""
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
			for _, file := range report.Files {
				for _, test := range file.Tests {
					if stem == test.Name || strings.HasPrefix(stem, test.Name+"__") {
						candidates = append(candidates, file.Output+":"+test.Name)
					}
				}
			}
			report.Assets = append(report.Assets, Asset{Source: path, Path: filepath.ToSlash(target), SHA256: hex.EncodeToString(sum[:]), TestCandidates: candidates})
			return nil
		})
		if err != nil {
			return report, err
		}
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
