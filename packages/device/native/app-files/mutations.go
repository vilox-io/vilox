package main

import (
	"fmt"
	"os"
)

type mutationResult struct {
	Protocol  int    `json:"protocol"`
	Operation string `json:"operation"`
	Path      string `json:"path"`
	Atomic    bool   `json:"atomic"`
	Completed bool   `json:"completed"`
	Parents   *bool  `json:"parents,omitempty"`
	Recursive *bool  `json:"recursive,omitempty"`
}

func (r request) isMutation() bool {
	return r.Operation == "mkdir" || r.Operation == "remove" || r.Operation == "push" || r.Operation == "push-stream" || r.Operation == "push-cleanup"
}

// The caller admits the root and records dispatch before entering this path.
// Errors may follow partial recursive changes and must remain outcome-unknown.
// Completion means the filesystem call returned successfully; it is not an
// atomic snapshot, an inode compare-and-swap, or a durable power-loss verdict.
func mutate(root *os.Root, r request) (mutationResult, error) {
	if err := r.validate(); err != nil {
		return mutationResult{}, err
	}
	if r.Operation != "mkdir" && r.Operation != "remove" {
		return mutationResult{}, fmt.Errorf("readonly request cannot enter mutation path")
	}
	var err error
	switch r.Operation {
	case "mkdir":
		if *r.Parents {
			err = root.MkdirAll(r.Path, 0700)
		} else {
			err = root.Mkdir(r.Path, 0700)
		}
	case "remove":
		if *r.Recursive {
			err = root.RemoveAll(r.Path)
		} else {
			err = root.Remove(r.Path)
		}
	}
	if err != nil {
		return mutationResult{}, err
	}
	return mutationResult{Protocol: 1, Operation: r.Operation, Path: r.Path, Atomic: false, Completed: true, Parents: r.Parents, Recursive: r.Recursive}, nil
}
