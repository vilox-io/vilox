package orchestrator

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox/engine/contracts"
)

const traceAuthorMaxBytes = 1 << 20

// readTraceAuthor returns the first archived author failure whose code
// matches the verdict. An empty code selects the first failure. A missing
// root or failures.json is absence, not an error; damaged, oversized or
// non-file content reports a distinguishable failure. The returned trace
// drops message and stack text entirely: messageCode keeps only a leading
// code token, and only when it differs from the failure's own code.
func readTraceAuthor(root *os.Root, code string) (*contracts.TraceAuthorFailure, error) {
	if root == nil {
		return nil, nil
	}
	info, err := root.Stat("failures.json")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("RUN_TRACE_AUTHOR_INVALID")
	}
	if info.Size() > traceAuthorMaxBytes {
		return nil, errors.New("RUN_TRACE_AUTHOR_OVERSIZED")
	}
	file, err := root.Open("failures.json")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, traceAuthorMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > traceAuthorMaxBytes {
		return nil, errors.New("RUN_TRACE_AUTHOR_OVERSIZED")
	}
	var failures []json.RawMessage
	if json.Unmarshal(raw, &failures) != nil || len(failures) == 0 {
		return nil, errors.New("RUN_TRACE_AUTHOR_INVALID")
	}
	var failure contracts.AuthorFailure
	for _, entry := range failures {
		if contracts.Validate("AuthorFailure", entry) != nil {
			return nil, errors.New("RUN_TRACE_AUTHOR_INVALID")
		}
		var item contracts.AuthorFailure
		if json.Unmarshal(entry, &item) != nil {
			return nil, errors.New("RUN_TRACE_AUTHOR_INVALID")
		}
		if code == "" || item.Code == code {
			failure = item
			break
		}
	}
	if failure.Code == "" {
		return nil, nil
	}
	trace := &contracts.TraceAuthorFailure{
		Stage:                failure.Stage,
		Index:                failure.Index,
		Code:                 failure.Code,
		DiagnosticsTruncated: failure.DiagnosticsTruncated,
	}
	if errs.IsCode(failure.CauseCode) {
		trace.CauseCode = failure.CauseCode
	}
	token, _, _ := strings.Cut(failure.Message, ":")
	if strings.Contains(token, "_") && errs.IsCode(token) && token != failure.Code {
		trace.MessageCode = token
	}
	return trace, nil
}
