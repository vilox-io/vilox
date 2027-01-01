"""Select reviewed Lab identities from the product diff before building a candidate."""
import json
from pathlib import Path
import re
import subprocess

ROOT = Path(__file__).resolve().parents[1]
GROUPS = json.loads(Path(__file__).with_name("lab-cases.json").read_text())
ALL_CASES = sorted(case for cases in GROUPS.values() for case in cases)
PLATFORMS = ("android", "harmony", "ios")
# A change can affect several families. Always include a cold launch on affected platforms.
RULES = (
    (r"login|session_auth|user_session", "isolation mock-login"),
    (r"webview|webinspector|hybrid|agent_web_config", "web"),
    (r"keyboard|input_method|[/_]ime_|text_input|orchestrator/ops\.go", "keyboard forms"),
    (r"gesture|swipe|pinch|drag|orchestrator/ops\.go", "gestures"),
    # The raw coordinate swipe is exercised by pull-to-refresh in the list suite.
    (r"scroll|virtual_list|swipe|orchestrator/ops\.go", "lists"),
    (r"locator|selector|layout|native_action", "selectors readiness"),
    (r"interrupt|blocker|overlay", "obstruction overlays"),
    (r"deadline|timeout", "deadlines"),
    (r"orchestrator/perception\.go", "flow selectors canvas deadlines obstruction readiness"),
    (r"network|netplane|flowmatch|capture_proxy|/net[./_]|mocks?|grpc|tls", "network mock mock-login tls"),
    (r"agent_check|/model/|/capabilities\.go|/runanalysis/providers\.go|/agent\.ts|review|reference|visual|screenshot", "vision canvas"),
    (r"casepkg|/extensions/|/resources/|bindings|catalog|/plugins?/", "flow"),
    (r"replay-inputs|casepkg/collect|diagnosis_inputs", "mock mock-login"),
    (r"run_pause|orchestrator/(preflight|readiness)", "lifecycle isolation"),
    (r"run_queue|run_files|run_matrix|attempt_execution|rundir|orchestrator/(run|ops)\.go|lifecycle|handoff|scheduler", "lifecycle isolation"),
    (r"evidence|step_trace|observation|/expect\.ts", "canvas selectors"),
    (r"engine/contracts/observation\.go", "vision"),
    (r"worker/src/(runner|context|operation|project|validators)|worker/scripts/assets\.mjs|contracts/(schema|validate\.go|method_schema\.go|json\.go)",
     "flow selectors canvas network"),
    # A Device update can change preparation, capture and teardown behind the same API.
    (r"^engine/go\.mod$|device_runtime", "flow selectors canvas lifecycle network mock tls"),
)


def git(*args):
    return subprocess.check_output(["git", "-C", ROOT, *args], text=True).strip("\n")


def changed_paths(base, source):
    paths = git("diff", "--name-only", "--no-renames", "-z", base, source).strip("\0").split("\0")
    for path in filter(None, paths):
        # A version bump touches the Worker entry point and manifests on every release.
        if path in {"worker/src/index.ts", "worker/package.json", "worker/package-lock.json"}:
            diff = git("diff", "-U0", base, source, "--", path)
            edits = [line[1:] for line in diff.splitlines() if line.startswith(("+", "-"))
                     and not line.startswith(("+++", "---"))]
            if edits and all(re.fullmatch(r'\s*(?:export const VERSION = |"version": )"\d+\.\d+\.\d+"[,;]?', line)
                             for line in edits):
                continue
        yield path


def select(paths, full=False):
    if full:
        return sorted(GROUPS), list(PLATFORMS)
    groups, platforms = set(), set()
    for path in paths:
        if (path.endswith((".md", "_test.go", ".test.ts", ".test.mjs"))
                or path.startswith(("studio/", "docs/", "skills/", "engine/cmd/vilox/", "engine/internal/mcpserver/"))
                or path in {".codex-plugin/plugin.json", "CHANGELOG.md", ".gitignore", "LICENSE", "NOTICE"}):
            continue
        name = path.lower()
        specific = {platform for platform in PLATFORMS
                    if re.search(r"(^|[/_.-])" + platform + r"($|[/_.-]|sign)", name)}
        platforms.update(specific or PLATFORMS)
        groups.add("launch")
        matched = False
        for pattern, selection in RULES:
            if re.search(pattern, name):
                groups.update(selection.split())
                matched = True
        if not matched and not name.startswith(("packaging/", ".github/", "scripts/")):
            # Unclassified runtime changes exercise a real interaction and backend.
            groups.add("flow")
    return sorted(groups), sorted(platforms)


def build_plan(full=False):
    source = git("rev-parse", "HEAD")
    tags = git("tag", "--list", "v*", "--sort=-version:refname").splitlines()
    base = next((tag for tag in tags if re.fullmatch(r"v\d+\.\d+\.\d+", tag)), None)
    if not base:
        raise SystemExit("Fetch the published product tags before planning Lab acceptance")
    base_sha = git("rev-parse", base + "^{commit}")
    paths = sorted(changed_paths(base_sha, source))
    groups, platforms = select(paths, full)
    return {"mode": "full" if full else "impact", "source": source, "base": base,
            "baseCommit": base_sha, "paths": paths, "groups": groups,
            "roles": [p + "/simulator" for p in platforms],
            "cases": sorted(case for name in groups for case in GROUPS[name])}


def validate_plan(plan):
    if not re.fullmatch(r"[0-9a-f]{40}", plan.get("source", "")) or not re.fullmatch(r"[0-9a-f]{40}", plan.get("baseCommit", "")):
        raise SystemExit("Missing candidate or baseline commit")
    if plan.get("mode") not in ("impact", "full"):
        raise SystemExit("Unknown release plan mode")
    groups, platforms = select(plan["paths"], plan["mode"] == "full")
    if (plan["groups"] != groups or plan["roles"] != [p + "/simulator" for p in platforms]
            or plan["cases"] != sorted(case for name in groups for case in GROUPS[name])):
        raise SystemExit("Selection differs from the release impact rules")
    if not ALL_CASES or not GROUPS.get("launch") or not GROUPS.get("vision"):
        raise SystemExit("Missing required Lab groups")
    if len(ALL_CASES) != len(set(ALL_CASES)):
        raise SystemExit("A Lab identity is assigned to multiple groups")
