#!/usr/bin/env python3
"""Export the current HEAD as a history-free tree for public release.

The output directory becomes a brand-new git repository with a single commit,
so no internal history, branches or remotes travel with it. Internal paths are
dropped, and the result is scanned against a local deny list before the script
reports success. The keyword list lives outside this repository on purpose:
this file ships in the public tree.

Usage:
    python3 scripts/export-oss.py --output ../vilox-oss --deny-list ./oss-deny.txt

Exit codes: 0 clean export, 1 deny-list hits, 2 usage or export failure.
"""

from __future__ import annotations

import argparse
import os
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unicodedata
from pathlib import Path

COMMIT_MESSAGE = "Initial public release"
AUTHOR_NAME = "Vilox Maintainers"
AUTHOR_EMAIL = "maintainers@vilox.dev"

MARKER = Path(".git") / "info" / "oss-export"

DEFAULT_EXCLUDES = (
    "AGENTS.local.md",
    "extensions/bilibili",
    "lab/runs",
    "checks",
    "studio/output",
    "studio/.playwright-cli",
    ".checks",
    ".toolchains",
    "dist",
    "node_modules",
    "third_party/scrcpy/build",
    "third_party/scrcpy/source",
    "third_party/scrcpy/source.tar.gz",
)

AGENTS_ANCHOR = "- Vilox 是通用移动端测试平台"
AGENTS_REPLACEMENT = (
    "- Vilox 是通用移动端测试平台。换任何 App 都要能跑，要求快、准、稳、可信。"
    "平台专属能力只以外部插件接入，底座代码不得包含任何单一被测方的业务逻辑。"
)


def fail(message: str) -> "NoReturn":
    print(f"export-oss: {message}", file=sys.stderr)
    raise SystemExit(2)


def git(args: list[str], cwd: Path, env: dict | None = None) -> str:
    proc = subprocess.run(
        ["git", *args],
        cwd=str(cwd),
        env=env,
        check=False,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    if proc.returncode != 0:
        detail = proc.stderr.strip() or proc.stdout.strip()
        fail(f"git {' '.join(args)} failed: {detail}")
    return proc.stdout


def prepare_output(output: Path, source: Path, force: bool) -> None:
    resolved = output.resolve()
    source_resolved = source.resolve()
    if resolved == source_resolved or source_resolved in resolved.parents:
        fail("output must live outside the source repository")
    if resolved.exists() and not resolved.is_dir():
        fail("output exists and is not a directory")
    if resolved.is_dir() and any(resolved.iterdir()):
        if not force or not (resolved / MARKER).is_file():
            fail(
                "output directory is not empty; pass --force to replace a previous "
                "export created by this script"
            )
        for child in resolved.iterdir():
            if child.is_dir() and not child.is_symlink():
                shutil.rmtree(child)
            else:
                child.unlink()
    resolved.mkdir(parents=True, exist_ok=True)


def export_tree(source: Path, output: Path) -> None:
    with tempfile.NamedTemporaryFile(suffix=".tar") as handle:
        archive = Path(handle.name)
        git(["archive", "--format=tar", "-o", str(archive), "HEAD"], source)
        with tarfile.open(archive) as tar:
            tar.extractall(output, filter="data")


def is_excluded(rel: str, excludes: tuple[str, ...]) -> bool:
    return any(rel == item or rel.startswith(item + "/") for item in excludes)


def prune(output: Path, excludes: tuple[str, ...]) -> list[str]:
    removed: list[str] = []
    for path in sorted(output.rglob("*")):
        rel = path.relative_to(output).as_posix()
        if rel == ".git" or rel.startswith(".git/"):
            continue
        if path.is_dir() or not is_excluded(rel, excludes):
            continue
        path.unlink()
        removed.append(rel)
    for path in sorted(output.rglob("*"), reverse=True):
        if path.is_dir() and not any(path.iterdir()):
            path.rmdir()
    return removed


def neutralize_agents_md(output: Path) -> None:
    path = output / "AGENTS.md"
    if not path.is_file():
        return
    lines = path.read_text(encoding="utf-8").splitlines(keepends=True)
    matches = [i for i, line in enumerate(lines) if line.lstrip().startswith(AGENTS_ANCHOR)]
    if len(matches) != 1:
        fail(f"AGENTS.md: expected exactly one line starting with {AGENTS_ANCHOR!r}, found {len(matches)}")
    index = matches[0]
    ending = "\n" if lines[index].endswith("\n") else ""
    lines[index] = AGENTS_REPLACEMENT + ending
    path.write_text("".join(lines), encoding="utf-8")


def include_self(source: Path, output: Path) -> str:
    script = Path(__file__).resolve()
    try:
        rel = script.relative_to(source)
    except ValueError:
        rel = Path("scripts") / script.name
    dest = output / rel
    existed = dest.is_file()
    dest.parent.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(script, dest)
    dest.chmod(0o755)
    return f"{rel.as_posix()} ({'updated' if existed else 'added'})"


def create_repository(output: Path) -> str:
    env = dict(os.environ)
    env.update(
        {
            "GIT_AUTHOR_NAME": AUTHOR_NAME,
            "GIT_AUTHOR_EMAIL": AUTHOR_EMAIL,
            "GIT_COMMITTER_NAME": AUTHOR_NAME,
            "GIT_COMMITTER_EMAIL": AUTHOR_EMAIL,
            "GIT_CONFIG_GLOBAL": os.devnull,
            "GIT_CONFIG_SYSTEM": os.devnull,
        }
    )
    git(["init", "-q", "-b", "main"], output, env)
    (output / MARKER).write_text("Created by scripts/export-oss.py\n", encoding="utf-8")
    git(["add", "-A"], output, env)
    on_disk = {
        path.relative_to(output).as_posix()
        for path in output.rglob("*")
        if path.is_file() and ".git/" not in path.relative_to(output).as_posix()
    }
    tracked = set(git(["ls-files", "-z"], output, env).split("\0")) - {""}
    missing = sorted(on_disk - tracked)
    if missing:
        fail("files were not added to the export (check .gitignore):\n  " + "\n  ".join(missing))
    git(["-c", "commit.gpgsign=false", "commit", "-q", "-m", COMMIT_MESSAGE], output, env)
    if git(["rev-list", "--count", "HEAD"], output, env).strip() != "1":
        fail("exported repository must contain exactly one commit")
    if git(["remote"], output, env).strip():
        fail("exported repository must not have remotes")
    if git(["status", "--porcelain"], output, env).strip():
        fail("exported tree is dirty after commit")
    return git(["rev-parse", "HEAD"], output, env).strip()


def load_needles(path: Path) -> list[str]:
    if not path.is_file():
        fail(f"deny list not found: {path}")
    needles = []
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        needles.append(line)
    if not needles:
        fail(f"deny list is empty: {path}")
    return needles


def byte_patterns(needle: str) -> list[tuple[bytes, bool]]:
    forms = {needle, unicodedata.normalize("NFC", needle), unicodedata.normalize("NFD", needle)}
    patterns: list[tuple[bytes, bool]] = []
    for form in sorted(forms):
        if form.isascii():
            patterns.append((form.encode("utf-8").lower(), True))
        else:
            patterns.append((form.encode("utf-8"), False))
    return patterns


def scan_bytes(data: bytes, patterns: list[tuple[bytes, bool]]) -> list[tuple[int, str]]:
    lowered = data.lower() if any(ci for _, ci in patterns) else data
    offsets: dict[int, str] = {}
    for raw, case_insensitive in patterns:
        haystack = lowered if case_insensitive else data
        start = 0
        while True:
            found = haystack.find(raw, start)
            if found < 0:
                break
            offsets.setdefault(found, raw.decode("utf-8", "replace"))
            start = found + max(len(raw), 1)
    return sorted(offsets.items())


def scan(output: Path, needles: list[str]) -> tuple[list[str], dict[str, int]]:
    patterns = {needle: byte_patterns(needle) for needle in needles}
    hits: list[str] = []
    counts = {needle: 0 for needle in needles}
    for path in sorted(output.rglob("*")):
        rel = path.relative_to(output).as_posix()
        if rel == ".git" or rel.startswith(".git/") or not path.is_file():
            continue
        data = path.read_bytes()
        binary = b"\x00" in data[:8192]
        seen: set[tuple[int, str]] = set()
        for needle, pats in patterns.items():
            for offset, matched in scan_bytes(data, pats):
                if (offset, needle) in seen:
                    continue
                seen.add((offset, needle))
                line = data.count(b"\n", 0, offset) + 1
                column = offset - data.rfind(b"\n", 0, offset)
                suffix = f"\t[binary offset {offset}]" if binary else ""
                hits.append(f"{rel}:{line}:{column}\t{needle}{suffix}")
                counts[needle] += 1
    return hits, counts


def main() -> int:
    parser = argparse.ArgumentParser(description="Export HEAD as a history-free public tree.")
    parser.add_argument("--output", required=True, help="destination directory")
    parser.add_argument("--deny-list", required=True, help="local file with one keyword per line")
    parser.add_argument(
        "--source",
        default=str(Path(__file__).resolve().parent.parent),
        help="repository to export from (default: this checkout)",
    )
    parser.add_argument(
        "--exclude",
        action="append",
        default=[],
        metavar="PATH",
        help="additional path to drop from the export (repeatable)",
    )
    parser.add_argument("--report", help="write the gate report to this file")
    parser.add_argument("--force", action="store_true", help="replace a previous export")
    args = parser.parse_args()

    source = Path(args.source).resolve()
    output = Path(args.output)
    deny_list = Path(args.deny_list).resolve()
    excludes = tuple(dict.fromkeys((*DEFAULT_EXCLUDES, *args.exclude)))

    head = git(["rev-parse", "HEAD"], source).strip()
    needles = load_needles(deny_list)
    prepare_output(output, source, args.force)
    export_tree(source, output)
    removed = prune(output, excludes)
    neutralize_agents_md(output)
    self_path = include_self(source, output)
    commit = create_repository(output)

    hits, counts = scan(output, needles)
    files = sum(
        1
        for path in output.rglob("*")
        if path.is_file() and ".git/" not in path.relative_to(output).as_posix()
    )

    lines = [
        f"source HEAD: {head}",
        f"output:      {output.resolve()}",
        f"commit:      {commit}",
        f"files:       {files}",
        f"self:        {self_path}",
        f"excluded:    {len(removed)}",
    ]
    for item in removed:
        lines.append(f"  - {item}")
    lines.append("")
    lines.append(f"deny-list:   {len(needles)} keywords from {deny_list}")
    if hits:
        lines.append(f"gate:        FAIL ({len(hits)} hits)")
        lines.extend(hits)
        per_keyword = [f"  {needle}: {counts[needle]}" for needle in needles if counts[needle]]
        lines.append("per keyword:")
        lines.extend(per_keyword)
    else:
        lines.append("gate:        PASS")

    text = "\n".join(lines) + "\n"
    sys.stdout.write(text)
    if args.report:
        Path(args.report).write_text(text, encoding="utf-8")
    return 1 if hits else 0


if __name__ == "__main__":
    raise SystemExit(main())
