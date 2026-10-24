package main

import (
	"encoding/json"
	"fmt"
	"io"

	"dev.vilox/engine/internal/client"
)

type callErrorView struct {
	*client.CallError
	Message string              `json:"message"`
	Related []*client.CallError `json:"relatedErrors,omitempty"`
}

// Cleanup can fail after an earlier RPC (for example an archive read). Retain
// every original request locator instead of discarding a joined mutation error.
func structuredCallError(err error) *callErrorView {
	var calls []*client.CallError
	var visit func(error)
	visit = func(current error) {
		if current == nil {
			return
		}
		if call, ok := current.(*client.CallError); ok {
			calls = append(calls, call)
			return
		}
		if joined, ok := current.(interface{ Unwrap() []error }); ok {
			for _, cause := range joined.Unwrap() {
				visit(cause)
			}
		} else if wrapped, ok := current.(interface{ Unwrap() error }); ok {
			visit(wrapped.Unwrap())
		}
	}
	visit(err)
	if len(calls) == 0 {
		return nil
	}
	return &callErrorView{CallError: calls[0], Message: err.Error(), Related: calls[1:]}
}

func writeCLIError(output io.Writer, err error) {
	if details := structuredCallError(err); details != nil {
		_ = json.NewEncoder(output).Encode(details)
		return
	}
	fmt.Fprintln(output, err)
}
