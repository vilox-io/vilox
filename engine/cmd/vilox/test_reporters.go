package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	productcli "dev.vilox/engine/internal/cli"
	"dev.vilox/engine/internal/contracts"
)

func writeTestReporters(ctx context.Context, c reportCaller, workspace, runID string, reporters []string, directory string) (paths map[string]string, result error) {
	opened, err := c.Call(ctx, "report.open", workspace, map[string]any{"runId": runID})
	if err != nil {
		return nil, err
	}
	var lease struct {
		LeaseID string `json:"leaseId"`
	}
	if contracts.DecodeJSON(opened, &lease) != nil || lease.LeaseID == "" {
		return nil, errors.New("REPORT_VIEW_INVALID")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := c.Call(cleanup, "report.close", workspace, map[string]any{"leaseId": lease.LeaseID})
		result = errors.Join(result, err)
	}()
	raw, err := c.Call(ctx, "report.get", workspace, map[string]any{"runId": runID})
	if err != nil {
		return nil, err
	}
	report, err := productcli.SealedReport(raw, workspace, runID)
	if err != nil {
		return nil, err
	}
	directory, err = filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	paths = map[string]string{}
	needArchive := false
	for _, reporter := range reporters {
		switch reporter {
		case "junit":
			body, err := productcli.JUnit(report)
			if err != nil {
				return paths, err
			}
			path := filepath.Join(directory, "junit.xml")
			if err := writeNewReportFile(path, body); err != nil {
				return paths, err
			}
			paths[reporter] = path
		case "html", "trace":
			needArchive = true
		default:
			return nil, errors.New("REPORTER_INVALID")
		}
	}
	if needArchive {
		descriptor, err := c.Call(ctx, "report.export", workspace, map[string]any{"runId": runID})
		if err != nil {
			return paths, err
		}
		archive, err := downloadReportContext(ctx, c, workspace, descriptor, filepath.Join(directory, "trace.zip"))
		if err != nil {
			return paths, err
		}
		for _, reporter := range reporters {
			if reporter == "trace" {
				paths[reporter] = archive
			}
			if reporter == "html" {
				htmlDir := filepath.Join(directory, "html")
				if err := os.Mkdir(htmlDir, 0700); err != nil {
					return paths, err
				}
				path, err := extractTrace(ctx, archive, htmlDir)
				if err != nil {
					return paths, err
				}
				paths[reporter] = path
			}
		}
	}
	receipt, err := json.MarshalIndent(map[string]any{"runId": runID, "workspaceId": workspace, "originalManifestHash": report.ManifestHash, "artifacts": paths}, "", "  ")
	if err != nil {
		return paths, err
	}
	if err := writeNewReportFile(filepath.Join(directory, "reporters.json"), receipt); err != nil {
		return paths, err
	}
	return paths, nil
}
func writeNewReportFile(path string, body []byte) (result error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		result = errors.Join(result, file.Close())
		if result != nil {
			_ = os.Remove(path)
		}
	}()
	_, result = file.Write(body)
	if result == nil {
		result = file.Sync()
	}
	return result
}
