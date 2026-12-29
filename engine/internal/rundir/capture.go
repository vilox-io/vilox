package rundir

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

var ErrRunFlowDetailUnavailable = errors.New("RUN_FLOW_DETAIL_UNAVAILABLE")

func (c *Cell) WriteFlow(flowID string, summary, detail []byte) error {
	if !c.executing {
		return errors.New("RUN_ATTEMPT_NOT_RUNNING")
	}
	var detailErr error
	if len(detail) != 0 {
		dir := filepath.Join(c.dir, "flows")
		detailErr = os.MkdirAll(dir, 0700)
		if detailErr == nil {
			detailErr = writeFileAtomic(filepath.Join(dir, flowID+".json"), detail)
		}
	}
	file, err := os.OpenFile(filepath.Join(c.dir, "flows.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return errors.Join(detailErr, err)
	}
	_, err = file.Write(append(summary, '\n'))
	return errors.Join(detailErr, err, file.Close())
}

func (c *Cell) ReadFlowArtifact(flowID string) ([]byte, error) {
	return ReadFlowArtifact(c.run.Root(), contracts.RunFlowCell{
		RunID: c.run.ID(), CaseID: c.caseID, DeviceID: c.deviceID, Attempt: int64(c.attempt),
	}, flowID)
}

func ReadFlowArtifact(workspaceRoot string, cell contracts.RunFlowCell, flowID string) ([]byte, error) {
	if err := validRunID(cell.RunID); err != nil {
		return nil, err
	}
	if cell.CaseID == "." || !fs.ValidPath(cell.CaseID) || !flowPathComponent(cell.DeviceID) || !flowPathComponent(flowID) || cell.Attempt < 1 {
		return nil, errors.New("RUN_FLOW_REFERENCE_INVALID")
	}
	cellPath := AttemptPath(cell.CaseID, cell.DeviceID, int(cell.Attempt))
	root, err := os.OpenRoot(workspaceRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	raw, err := root.ReadFile(filepath.Join("runs", cell.RunID, filepath.FromSlash(cellPath), "flows", flowID+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrRunFlowDetailUnavailable
	}
	return raw, err
}

func flowPathComponent(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.ContainsAny(value, `/\`)
}

func RecentFlows(workspaceRoot string, limit int) ([]contracts.NetworkFlowSummary, error) {
	runs, err := List(workspaceRoot)
	if err != nil {
		return nil, err
	}
	if len(runs) > limit {
		runs = runs[:limit]
	}
	root, err := os.OpenRoot(workspaceRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	flows := []contracts.NetworkFlowSummary{}
	for _, item := range runs {
		run, err := Open(workspaceRoot, item.RunID)
		if err != nil {
			return nil, err
		}
		plan := run.Plan()
		hasCell := plan.CellMatcher()
		for _, testCase := range plan.Cases {
			if testCase.CaseID == "." || !fs.ValidPath(testCase.CaseID) {
				return nil, errors.New("RUN_FLOW_REFERENCE_INVALID")
			}
			for _, deviceID := range plan.Devices {
				if !hasCell(testCase.CaseID, deviceID) {
					continue
				}
				if !flowPathComponent(deviceID) {
					return nil, errors.New("RUN_FLOW_REFERENCE_INVALID")
				}
				dir := filepath.Join("runs", item.RunID, filepath.FromSlash(testCase.CaseID), deviceID, "attempts")
				entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return nil, err
				}
				for _, entry := range entries {
					attempt, err := strconv.Atoi(entry.Name())
					if !entry.IsDir() || err != nil || attempt < 1 || fmt.Sprintf("%03d", attempt) != entry.Name() {
						continue
					}
					source := &contracts.RunFlowCell{RunID: item.RunID, CaseID: testCase.CaseID, DeviceID: deviceID, Attempt: int64(attempt)}
					file, err := root.Open(filepath.Join(dir, entry.Name(), "flows.jsonl"))
					if errors.Is(err, fs.ErrNotExist) {
						continue
					}
					if err != nil {
						return nil, err
					}
					rows, err := readAttemptFlows(file, source)
					if err != nil {
						return nil, err
					}
					flows = append(flows, rows...)
				}
			}
		}
	}
	return flows, nil
}

func readAttemptFlows(file *os.File, source *contracts.RunFlowCell) ([]contracts.NetworkFlowSummary, error) {
	defer file.Close()
	var flows []contracts.NetworkFlowSummary
	reader := bufio.NewReader(file)
	for {
		line, err := reader.ReadBytes('\n')
		if err == io.EOF {
			return flows, nil
		}
		if err != nil {
			return nil, err
		}
		var flow contracts.NetworkFlowSummary
		if err := contracts.DecodeJSON(bytes.TrimSpace(line), &flow); err != nil {
			return nil, err
		}
		if !flowPathComponent(flow.FlowID) || flow.DeviceID != "" && flow.DeviceID != source.DeviceID {
			return nil, errors.New("RUN_FLOW_REFERENCE_INVALID")
		}
		flow.DeviceID = source.DeviceID
		flow.RunCell = source
		flows = append(flows, flow)
	}
}
