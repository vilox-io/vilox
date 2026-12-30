package orchestrator

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/hoststorage"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

func diskCheck(code, label, path string) contracts.RunPreflightCheck {
	check := contracts.RunPreflightCheck{Code: code, Level: "ok", Message: label + "可用空间"}
	available, err := hoststorage.Available(path)
	if err != nil {
		check.Level, check.Message = "unknown", label+"容量读取失败，请核对挂载和访问权限"
		return check
	}
	check.AvailableBytes = &available
	if available <= 0 {
		check.Level, check.Message = "blocked", label+"空间已用尽，请释放空间后再运行"
	}
	return check
}

func (o *Orchestrator) storageChecks(ctx context.Context, workspaceRoot string, cells []rundir.CellRef, repeat int64) []contracts.RunPreflightCheck {
	archive := diskCheck("RUN_ARCHIVE_SPACE", "运行归档", filepath.Join(workspaceRoot, "runs"))
	state := diskCheck("ENGINE_STATE_SPACE", "Engine 状态目录", o.Store.Root)
	if archive.Level == "ok" && len(cells) > 0 {
		ref, err := rundir.ReferenceUsage(ctx, workspaceRoot, cells, repeat)
		switch {
		case err != nil:
			archive.Level, archive.Message = "unknown", "无法读取历史归档用量，请核对运行目录权限和记录"
		case ref.RunID == "":
			archive.Message += "，暂无与本请求相同用例/设备组合且完整通过的历史归档"
		default:
			archive.ReferenceRunID, archive.ReferenceBytes = ref.RunID, ref.Bytes
			archive.Message += "，参考相同用例/设备组合的历史归档，实际用量取决于截图、请求和日志"
			if ref.Bytes > *archive.AvailableBytes {
				archive.Level, archive.Message = "warning", "可用空间少于相同组合的历史归档用量，建议先释放空间"
			}
		}
	}
	return []contracts.RunPreflightCheck{archive, state}
}

func (o *Orchestrator) checkRunSpace(root string) error {
	for _, path := range []string{filepath.Join(root, "runs"), o.Store.Root} {
		if n, err := hoststorage.Available(path); err == nil && n <= 0 {
			return fmt.Errorf("RUN_DISK_FULL: free host space for %s before starting a run", path)
		}
	}
	return nil
}

func stoppedCell(ctx context.Context) (string, string) {
	if cause := context.Cause(ctx); hoststorage.Failure(cause) != nil {
		return rundir.StatusBlocked, errs.CodeOf(cause)
	}
	return rundir.StatusCancelled, "CANCELLED"
}
