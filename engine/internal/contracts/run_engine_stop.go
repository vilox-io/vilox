package contracts

const EngineStoppedBeforeStart = "engine_stopped_before_start"

const DeviceStoppedForRecovery = "device_stopped_for_recovery"

// RunParkedForEngineStop describes the persisted queue, not the closure of
// device, worker or network producers. Shutdown verifies those separately.
func RunParkedForEngineStop(run Run) bool {
	if run.Kind == "exploration" || run.SealedAt != "" || run.CancelRequested || run.Lifecycle != "waiting_for_devices" || run.AssignmentRevision == 0 {
		return false
	}
	pending := false
	for _, cell := range run.Assignments {
		switch cell.State {
		case "pending":
			if cell.DeviceID != "" || len(cell.AttemptIDs) != 0 || cell.Reason != EngineStoppedBeforeStart || cell.AssignmentRevision != run.AssignmentRevision {
				return false
			}
			pending = true
		case "finished", "not_run":
		default:
			return false
		}
	}
	return pending
}
