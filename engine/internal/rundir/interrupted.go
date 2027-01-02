package rundir

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

const ReasonNotDispatched = "RUN_NOT_DISPATCHED"

// Every repetition creates its directory before any device operation.
// Losing the first trace cannot make a later repetition safe to dispatch.
func noAttemptStarted(workspace, runID string, cell CellResult) bool {
	runs, err := openRunsRoot(workspace)
	if err != nil {
		return false
	}
	defer runs.Close()
	attempts := filepath.Dir(AttemptPath(cell.CaseID, cell.DeviceID, 1))
	_, err = runs.Lstat(filepath.Join(runID, attempts))
	return errors.Is(err, os.ErrNotExist)
}

// Workspaces may be shared by independent Engine instances. A run holds its
// directory from creation to Finish. The OS releases it if the process dies.
func lockRunDir(dir string) (*os.File, error) {
	file, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// Interrupt abandoned runs on a cold start, including runs that stopped
// during cleanup after their last result. Never replay a device operation.
func InterruptAbandoned(root string) error {
	runs, err := List(root)
	if err != nil {
		return err
	}
	var issues []error
	for _, item := range runs {
		if item.Status != StatusRunning && item.Status != StatusQueued {
			continue
		}
		err := interruptRun(root, item.RunID)
		if err != nil && !errors.Is(err, syscall.EWOULDBLOCK) {
			issues = append(issues, err)
		}
	}
	return errors.Join(issues...)
}

func interruptRun(root, id string) error {
	if err := validRunID(id); err != nil {
		return err
	}
	lock, err := lockRunDir(filepath.Join(root, "runs", id))
	if err != nil {
		return err
	}
	defer lock.Close()
	run, err := Open(root, id)
	if err != nil || Terminal(run.record.Status) {
		return err
	}
	plan := run.Plan()
	hasCell := plan.CellMatcher()
	running := map[CellRef]CellResult{}
	for _, row := range run.observedRunning {
		running[CellRef{CaseID: row.CaseID, DeviceID: row.DeviceID}] = row
	}
	completed := map[CellRef]CellResult{}
	for _, row := range run.cells {
		completed[CellRef{CaseID: row.CaseID, DeviceID: row.DeviceID}] = row
		run.record.EvidenceIncomplete = run.record.EvidenceIncomplete || row.EvidenceIncomplete
	}
	for _, item := range plan.Cases {
		for _, device := range plan.Devices {
			if !hasCell(item.CaseID, device) {
				continue
			}
			ref := CellRef{CaseID: item.CaseID, DeviceID: device}
			last := completed[ref]
			if last.Attempt >= max(1, plan.Repeat) || last.Status == StatusSkipped || last.Status == StatusBlocked || last.Status == StatusCancelled {
				continue
			}
			// Only the next unfinished attempt can have a partial trace.
			interrupted := CellResult{
				CaseID: item.CaseID, CasePath: item.Path, Title: item.Title, TestID: item.TestID,
				DeviceID: device, Attempt: last.Attempt + 1, Status: StatusInterrupted, Reason: "ENGINE_INTERRUPTED",
			}
			if active, found := running[ref]; found {
				if active.Attempt == interrupted.Attempt {
					interrupted.App = active.App
				}
			} else if last.Attempt == 0 && !run.record.EvidenceIncomplete && noAttemptStarted(root, id, interrupted) {
				interrupted.Reason = ReasonNotDispatched
			}
			run.cells = append(run.cells, interrupted)
		}
	}
	return run.Finish(StatusInterrupted)
}

// OpenObserved distinguishes a live external writer from an incomplete
// archive. A full volume can prevent both terminal files from being published.
// Hold the same directory lock as Finish while reading the terminal snapshot.
func OpenObserved(root, id string) (*Run, error) {
	run, err := Open(root, id)
	if err != nil || Terminal(run.record.Status) {
		return run, err
	}
	lock, err := lockRunDir(run.Dir())
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return run, nil
	}
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	run, err = Open(root, id)
	if err != nil {
		return nil, err
	}
	if !Terminal(run.record.Status) {
		return nil, errors.New("RUN_ARCHIVE_INCOMPLETE: writer exited before finalizing the run; check host disk space and Engine logs")
	}
	return run, nil
}
