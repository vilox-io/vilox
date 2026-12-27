package casepkg

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

const ManifestName = "case.json"

const (
	KindCase     = "case"
	KindHelper   = "helper"
	KindData     = "data"
	KindBaseline = "baseline"
	KindMock     = "mock"
)

type App struct {
	ID        string   `json:"id"`
	Name      string   `json:"name,omitempty"`
	Platforms []string `json:"platforms"`
}

type File struct {
	Path   string `json:"path"`
	Target string `json:"target"`
	Kind   string `json:"kind"`
}

type AuthorConfirmation struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}

type Dependency struct {
	SourceID string   `json:"sourceId,omitempty"`
	Kind     string   `json:"kind"`
	ID       string   `json:"id"`
	Version  string   `json:"version,omitempty"`
	As       string   `json:"as,omitempty"`
	Policy   string   `json:"policy,omitempty"`
	Revision string   `json:"revision,omitempty"`
	Actions  []string `json:"actions,omitempty"`
}

type Manifest struct {
	SchemaVersion       int                  `json:"schemaVersion"`
	ID                  string               `json:"id"`
	App                 App                  `json:"app"`
	Entries             []string             `json:"entries"`
	Dependencies        []Dependency         `json:"dependencies"`
	Files               []File               `json:"files"`
	AuthorConfirmations []AuthorConfirmation `json:"authorConfirmations,omitempty"`
}

type CollectedFile struct {
	Path          string   `json:"path"`
	Target        string   `json:"target"`
	Kind          string   `json:"kind"`
	Source        string   `json:"-"`
	MockResponses []string `json:"-"`
}

type Collection struct {
	ID                  string               `json:"id"`
	App                 App                  `json:"app"`
	Entries             []string             `json:"entries"`
	Dependencies        []Dependency         `json:"dependencies"`
	Files               []CollectedFile      `json:"files"`
	AuthorConfirmations []AuthorConfirmation `json:"authorConfirmations,omitempty"`
}

type CollectRequest struct {
	Root         string
	Entries      []string
	InputRefs    []string
	ID           string
	App          App
	Dependencies []Dependency
}

type InstallFile struct {
	Target string
	Digest string
}

type InstallRecord struct {
	CaseID         string        `json:"caseId"`
	Files          []InstallFile `json:"files"`
	ManifestTarget string        `json:"manifestTarget"`
	ManifestDigest string        `json:"manifestDigest"`
}

type InstallResult struct {
	CaseID    string     `json:"caseId"`
	Installed []string   `json:"installed"`
	Reused    []string   `json:"reused"`
	Conflicts []Conflict `json:"conflicts"`
}

type Conflict struct {
	Path           string `json:"path"`
	Target         string `json:"target"`
	BaselineDigest string `json:"baselineDigest,omitempty"`
	LocalDigest    string `json:"localDigest,omitempty"`
	UpstreamDigest string `json:"upstreamDigest,omitempty"`
}

type ConflictError struct {
	Conflicts []Conflict
}

func (e *ConflictError) Error() string {
	parts := make([]string, 0, len(e.Conflicts))
	for _, conflict := range e.Conflicts {
		detail := conflict.Target
		if conflict.BaselineDigest != "" || conflict.LocalDigest != "" || conflict.UpstreamDigest != "" {
			detail = fmt.Sprintf("%s (baseline=%s local=%s upstream=%s)", detail, conflict.BaselineDigest, conflict.LocalDigest, conflict.UpstreamDigest)
		}
		parts = append(parts, detail)
	}
	return "CASE_INSTALL_CONFLICT: " + strings.Join(parts, ", ")
}

type RemoveResult struct {
	CaseID  string   `json:"caseId"`
	Removed []string `json:"removed"`
	Kept    []string `json:"kept"`
}

type FileDiff struct {
	Path           string `json:"path"`
	BaselineDigest string `json:"baselineDigest,omitempty"`
	LocalDigest    string `json:"localDigest,omitempty"`
	UpstreamDigest string `json:"upstreamDigest,omitempty"`
	LocalChange    string `json:"localChange,omitempty"`
	UpstreamChange string `json:"upstreamChange,omitempty"`
	SameResult     bool   `json:"sameResult,omitempty"`
}

type DiffResult struct {
	Local     []FileDiff `json:"local"`
	Upstream  []FileDiff `json:"upstream"`
	Conflicts []FileDiff `json:"conflicts"`
}

func (c Collection) Manifest() Manifest {
	files := make([]File, 0, len(c.Files))
	for _, item := range c.Files {
		files = append(files, File{Path: item.Path, Target: item.Target, Kind: item.Kind})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	entries := make([]string, 0, len(c.Entries))
	entries = append(entries, c.Entries...)
	sort.Strings(entries)
	dependencies := make([]Dependency, 0, len(c.Dependencies))
	for _, dependency := range c.Dependencies {
		dependencies = append(dependencies, dependency.clone())
	}
	return Manifest{
		SchemaVersion:       1,
		ID:                  c.ID,
		App:                 c.App,
		Entries:             entries,
		Dependencies:        dependencies,
		Files:               files,
		AuthorConfirmations: append([]AuthorConfirmation(nil), c.AuthorConfirmations...),
	}
}

func invalid(code, detail string) error {
	if detail == "" {
		return errors.New(code)
	}
	return fmt.Errorf("%s: %s", code, detail)
}
