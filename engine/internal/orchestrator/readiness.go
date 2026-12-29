package orchestrator

import (
	"context"
	"os"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// Reuse the image inventory and PNG validation results across registered tests in a file.
type caseVisualInventory struct {
	entry   string
	images  map[string]bool
	root    string
	invalid map[string]bool
	local   bool
	err     error
}

func inspectCaseImages(root, entry string) *caseVisualInventory {
	v := &caseVisualInventory{entry: entry, root: root, invalid: map[string]bool{}}
	pkg, found, err := caseManifestForEntry(root, entry)
	if err != nil {
		v.err = err
		return v
	}
	if found && strings.HasPrefix(entry, "cases/"+pkg.ID+"/") {
		installed, err := casepkg.IsInstalled(root, pkg.ID)
		if err != nil {
			v.err = err
			return v
		}
		v.local = !installed
	}
	v.images, v.err = casepkg.PackageReferences(root, map[string]bool{entry: true})
	return v
}

func (v *caseVisualInventory) validImage(name string) bool {
	if invalid, checked := v.invalid[name]; checked {
		return !invalid
	}
	root, err := os.OpenRoot(v.root)
	if err != nil {
		return false
	}
	defer root.Close()
	file, err := casepkg.OpenReference(root, name)
	if err == nil {
		file.Close()
	}
	v.invalid[name] = err != nil
	return err == nil
}

func (v *caseVisualInventory) describe(test workersup.ManifestTest) []contracts.CaseVisualCheck {
	checks := slices.Clone(test.VisualChecks)
	for i := range checks {
		check := &checks[i]
		if check.Reference == "" {
			continue
		}
		if v.err != nil {
			check.Dynamic = true
			continue
		}
		for _, platform := range []string{"android", "ios", "harmony"} {
			if check.Platform != "" && check.Platform != platform || len(test.Options.Platforms) > 0 && !slices.Contains(test.Options.Platforms, platform) {
				continue
			}
			path, err := casepkg.ReferencePath(v.entry, check.Reference, platform)
			if err != nil {
				check.Dynamic = true
				break
			}
			common, _ := casepkg.ReferencePath(v.entry, check.Reference, "")
			if !v.images[path] && !check.PlatformOnly {
				path = common
			}
			if v.images[path] {
				if v.validImage(path) {
					if check.Images == nil {
						check.Images = make(map[string]string)
					}
					check.Images[platform] = path
				} else {
					check.InvalidOn = append(check.InvalidOn, platform)
				}
			}
		}
		check.Authorable = v.local && !check.RequireExisting && !check.Dynamic
	}
	return checks
}

func (o *Orchestrator) preflightVisual(ctx context.Context, workspace, root string, req RunRequest, cases []rundir.Case, devices map[string]contracts.Device, pairs []rundir.CellRef, tests map[string]workersup.ManifestTest, result *contracts.RunPreflight) {
	files := map[string]*caseVisualInventory{}
	checks := map[string][]contracts.CaseVisualCheck{}
	for _, item := range cases {
		test := tests[item.TestID]
		if len(test.VisualChecks) == 0 {
			continue
		}
		if files[item.Path] == nil {
			files[item.Path] = inspectCaseImages(root, item.Path)
		}
		checks[item.CaseID] = files[item.Path].describe(test)
	}
	capabilities := map[string]bool{}
	configured := func(capability string) bool {
		if ok, known := capabilities[capability]; known {
			return ok
		}
		ok := false
		if o.Model != nil {
			_, err := o.Model.Start(ctx, workspace, capability)
			ok = err == nil
		}
		capabilities[capability] = ok
		return ok
	}
	for _, pair := range pairs {
		platform := devices[pair.DeviceID].Platform
		vision, decide := false, false
		add := func(code, level, message string) {
			result.Checks = append(result.Checks, contracts.RunPreflightCheck{CaseID: pair.CaseID, DeviceID: pair.DeviceID, Code: code, Level: level, Message: message})
		}
		for _, check := range checks[pair.CaseID] {
			if check.Platform != "" && check.Platform != platform {
				continue
			}
			if check.Dynamic {
				add("VISUAL_CHECK_DYNAMIC", "unknown", "运行时才能确认视觉检查条件："+check.ObligationID)
				continue
			}
			vision = true
			if check.Reference == "" {
				continue
			}
			if check.Images[platform] != "" {
				decide = true
				continue
			}
			if slices.Contains(check.InvalidOn, platform) {
				add("CASE_REFERENCE_IMAGE_INVALID", "blocked", "参考图无法读取或 PNG 格式无效："+check.Reference)
				continue
			}
			if check.Authorable && req.ReferenceDeviceID == pair.DeviceID {
				add("CASE_REFERENCE_AUTHORING", "warning", "业务条件通过后可创建参考图："+check.Reference)
			} else {
				add("CASE_REFERENCE_MISSING", "blocked", "缺少参考图："+check.Reference)
			}
		}
		if vision && !configured(model.VisionCapability) {
			add("VISION_NOT_CONFIGURED", "blocked", "请在工作区配置视觉模型")
		}
		if decide && !configured(model.DecideCapability) {
			add("DECIDE_NOT_CONFIGURED", "blocked", "请在工作区配置决策模型")
		}
	}
}

func readinessSelection(rows []contracts.RunReadiness, status string) contracts.RunPreflightSelection {
	selection := contracts.RunPreflightSelection{Cases: []string{}, DeviceIDs: []string{}, Cells: []contracts.RunCellRef{}}
	cases, devices := map[string]bool{}, map[string]bool{}
	for _, row := range rows {
		if row.Status != status {
			continue
		}
		if !cases[row.CaseID] {
			cases[row.CaseID] = true
			selection.Cases = append(selection.Cases, row.CaseID)
		}
		if !devices[row.DeviceID] {
			devices[row.DeviceID] = true
			selection.DeviceIDs = append(selection.DeviceIDs, row.DeviceID)
		}
		selection.Cells = append(selection.Cells, contracts.RunCellRef{CaseID: row.CaseID, DeviceID: row.DeviceID})
	}
	return selection
}

func summarizeReadiness(result *contracts.RunPreflight, cases []rundir.Case, pairs []rundir.CellRef) {
	titles := map[string]string{}
	for _, c := range cases {
		titles[c.CaseID] = c.Title
	}
	byScope := map[rundir.CellRef][]contracts.RunPreflightCheck{}
	for _, check := range result.Checks {
		if check.Level == "ok" {
			continue
		}
		key := rundir.CellRef{CaseID: check.CaseID, DeviceID: check.DeviceID}
		byScope[key] = append(byScope[key], check)
	}
	if result.Readiness == nil {
		result.Readiness = make([]contracts.RunReadiness, 0, len(pairs))
	}
	for _, pair := range pairs {
		row := contracts.RunReadiness{CaseID: pair.CaseID, DeviceID: pair.DeviceID, Title: titles[pair.CaseID], Status: "ready", Reasons: []string{}}
		for _, scope := range []rundir.CellRef{{}, {CaseID: pair.CaseID}, {DeviceID: pair.DeviceID}, pair} {
			for _, check := range byScope[scope] {
				if !slices.Contains(row.Reasons, check.Code) {
					row.Reasons = append(row.Reasons, check.Code)
				}
				switch {
				case check.Level == "blocked":
					row.Status = "blocked"
				case row.Status == "blocked":
					continue
				case check.Level == "unknown" || check.Code == "DEVICE_NOT_PREPARED" || check.Code == "DEVICE_BUSY":
					row.Status = "unknown"
				case check.Code == "CASE_REFERENCE_AUTHORING" && row.Status == "ready":
					row.Status = "authoring"
				}
			}
		}
		result.Readiness = append(result.Readiness, row)
	}
	result.Ready = readinessSelection(result.Readiness, "ready")
	result.Authoring = readinessSelection(result.Readiness, "authoring")
}
