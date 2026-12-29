package orchestrator

import (
	"context"
	"fmt"
	"maps"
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
	entry  string
	images map[string]bool
	root   string
	sizes  map[string]int64
	local  bool
	err    error
}

func inspectCaseImages(root, entry string) *caseVisualInventory {
	v := &caseVisualInventory{entry: entry, root: root, sizes: map[string]int64{}}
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
	if size, checked := v.sizes[name]; checked {
		return size > 0
	}
	root, err := os.OpenRoot(v.root)
	if err != nil {
		return false
	}
	defer root.Close()
	v.sizes[name] = 0
	file, err := casepkg.OpenReference(root, name)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false
	}
	v.sizes[name] = info.Size()
	return true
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
	sizes := map[string]int64{}
	for _, file := range files {
		maps.Copy(sizes, file.sizes)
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
			if req.Kind == "qualify" {
				add("CASE_QUALIFY_MODEL_REVIEW_REQUIRED", "blocked", "此文件含模型检查，请使用普通运行")
				break
			}
			if check.Dynamic {
				add("VISUAL_CHECK_DYNAMIC", "unknown", "运行时才能确认视觉检查条件："+check.ObligationID)
				continue
			}
			vision = true
			if check.Reference == "" {
				continue
			}
			if path := check.Images[platform]; path != "" {
				if size := sizes[path]; size > model.MaxReviewImageBytes {
					add("MODEL_IMAGE_TOO_LARGE", "blocked", fmt.Sprintf("参考图 %s 为 %d 字节，超过视觉评审上限 %d 字节", check.Reference, size, model.MaxReviewImageBytes))
					continue
				}
				decide = true
				continue
			}
			if slices.Contains(check.InvalidOn, platform) {
				add("CASE_REFERENCE_IMAGE_INVALID", "blocked", "参考图无法读取或 PNG 格式无效："+check.Reference)
				continue
			}
			if check.Authorable && req.ReferenceDeviceID == pair.DeviceID {
				scope := "共享"
				if check.PlatformOnly {
					scope = platform + " 专属"
				}
				add("CASE_REFERENCE_AUTHORING", "warning", "可补"+scope+"参考图 "+check.Reference)
			} else {
				message := "缺少参考图 " + check.Reference
				if check.Authorable {
					message += "，请由用例作者随包补齐"
				} else if check.RequireExisting {
					message += "，此检查要求已有图片"
				} else {
					message += "，请向用例作者获取完整用例包"
				}
				add("CASE_REFERENCE_MISSING", "blocked", message)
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

// Cells arrive in device order. Project both axes from the original plan:
// the first device may support only a suffix of the requested cases.
func readinessSelection(cases []rundir.Case, rows []contracts.RunReadiness, status string, allowed map[rundir.CellRef]string) contracts.RunPreflightSelection {
	selection := contracts.RunPreflightSelection{Cases: []string{}, DeviceIDs: []string{}, Cells: []contracts.RunCellRef{}}
	selected := map[string]bool{}
	devices := map[string]bool{}
	for _, row := range rows {
		cell := rundir.CellRef{CaseID: row.CaseID, DeviceID: row.DeviceID}
		if row.Status != status && allowed[cell] != status {
			continue
		}
		selected[row.CaseID] = true
		if !devices[row.DeviceID] {
			devices[row.DeviceID] = true
			selection.DeviceIDs = append(selection.DeviceIDs, row.DeviceID)
		}
		selection.Cells = append(selection.Cells, cell)
	}
	for _, item := range cases {
		if selected[item.CaseID] {
			selection.Cases = append(selection.Cases, item.CaseID)
		}
	}
	return selection
}

const unconfirmedCA = "CA_READINESS_UNKNOWN"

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
	unconfirmed := make(map[rundir.CellRef]string)
	for _, pair := range pairs {
		row := contracts.RunReadiness{CaseID: pair.CaseID, DeviceID: pair.DeviceID, Title: titles[pair.CaseID], Status: "ready", Reasons: []string{}}
		trustUnknown := false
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
				case check.Code == unconfirmedCA:
					trustUnknown = true
				case check.Level == "unknown" || check.Code == "DEVICE_NOT_PREPARED" || check.Code == "DEVICE_BUSY":
					row.Status = "unknown"
				case check.Code == "CASE_REFERENCE_AUTHORING" && row.Status == "ready":
					row.Status = "authoring"
				}
			}
		}
		// A CA probe is the only uncertainty an operator can elect to
		// include. Keep all other unknowns and every blocker out of both sets.
		if trustUnknown && (row.Status == "ready" || row.Status == "authoring") {
			unconfirmed[pair] = row.Status
			row.Status = "unknown"
		}
		result.Readiness = append(result.Readiness, row)
	}
	result.Ready = readinessSelection(cases, result.Readiness, "ready", nil)
	result.Authoring = readinessSelection(cases, result.Readiness, "authoring", nil)
	if len(unconfirmed) > 0 {
		result.IncludingUnconfirmedCa = &contracts.RunPreflightChoices{
			Ready:     readinessSelection(cases, result.Readiness, "ready", unconfirmed),
			Authoring: readinessSelection(cases, result.Readiness, "authoring", unconfirmed),
		}
	}
}
