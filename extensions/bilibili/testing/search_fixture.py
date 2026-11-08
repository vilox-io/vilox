#!/usr/bin/env python3
"""Audit and import real Bilibili search/recommend response captures.

This tool is deliberately offline and fail-closed.  It accepts only a closed,
complete capture for the exact ``app.bilibili.com/x/v2/search/recommend``
endpoint.  A 502, timeout, incomplete flow, overlay-only fixture, or a
successful response from another endpoint is diagnostic evidence, never a
replacement fixture.  Import copies the source archive bytes unchanged and
writes a provenance manifest; it does not rewrite requests or claim business
acceptance.
"""
from __future__ import annotations

import argparse
import base64
import hashlib
import json
import shutil
from pathlib import Path
from urllib.parse import urlsplit

HOST = "app.bilibili.com"
PATH = "/x/v2/search/recommend"
FORMAT = "vilox.bilibili-search-response-audit/v1"
IMPORT_FORMAT = "vilox.bilibili-search-response-fixture/v1"


def sha256(raw: bytes) -> str:
    return hashlib.sha256(raw).hexdigest()


def read_json(path: Path):
    return json.loads(path.read_text(encoding="utf-8"))


def url_parts(value: object):
    if not isinstance(value, str):
        return None, None
    parsed = urlsplit(value)
    return parsed.hostname, parsed.path


def _iter_dicts(value, location="$"):
    if isinstance(value, dict):
        yield location, value
        for key, child in value.items():
            yield from _iter_dicts(child, f"{location}.{key}")
    elif isinstance(value, list):
        for index, child in enumerate(value):
            yield from _iter_dicts(child, f"{location}[{index}]")


def _body_bytes(response: dict):
    """Read bytes only from explicit encoded/byte fields, never inventing JSON."""
    if isinstance(response.get("bodyBase64"), str):
        try:
            return base64.b64decode(response["bodyBase64"], validate=True), "bodyBase64"
        except Exception:
            return None, "bodyBase64_invalid"
    if isinstance(response.get("bodyBytesBase64"), str):
        try:
            return base64.b64decode(response["bodyBytesBase64"], validate=True), "bodyBytesBase64"
        except Exception:
            return None, "bodyBytesBase64_invalid"
    # A raw string is accepted only when the producer explicitly labels it as
    # UTF-8; this is still preserved as bytes and never parsed/re-serialized.
    if isinstance(response.get("body"), str) and response.get("bodyEncoding") == "utf-8":
        return response["body"].encode("utf-8"), "body_utf8"
    return None, "body_missing"


def inspect_entry(entry: dict, *, location: str):
    """Return a stable diagnostic for one possible replay entry."""
    reasons = []
    url = entry.get("url")
    host, path = url_parts(url)
    if host != HOST or path != PATH:
        reasons.append("endpoint_mismatch")
    if entry.get("method") != "GET":
        reasons.append("method_mismatch")
    response = entry.get("response")
    response_shape_ok = isinstance(response, dict)
    if not response_shape_ok:
        # Some flow exports put response fields at the entry root.  Do not
        # silently accept that shape: import requires the replay archive shape.
        reasons.append("response_object_required")
        response = entry
    status = response.get("status")
    if not isinstance(status, int):
        reasons.append("response_status_required")
    elif status < 200 or status >= 300:
        reasons.append(f"response_status_{status}")
    if entry.get("complete") is False or entry.get("incomplete") is True:
        reasons.append("flow_incomplete")
    if entry.get("lifecycle") not in (None, "closed"):
        reasons.append("flow_not_closed")
    if entry.get("error"):
        reasons.append("flow_error_present")
    source_kind = entry.get("sourceKind", "capture")
    if source_kind == "direct-upstream":
        if entry.get("sourceUrl") != url:
            reasons.append("direct_source_url_mismatch")
        if not entry.get("sourceFetchedAt"):
            reasons.append("direct_source_fetched_at_required")
    else:
        for key in ("sourceFlowId", "sourceBindingId", "requestBodySHA256"):
            if not entry.get(key):
                reasons.append(f"provenance_{key}_required")
        if not isinstance(entry.get("evidenceRefs"), list) or not entry.get("evidenceRefs"):
            reasons.append("provenance_evidenceRefs_required")
    body, body_source = _body_bytes(response)
    if body is None or not body:
        reasons.append(body_source)
    if source_kind == "direct-upstream" and body is not None:
        if entry.get("sourceResponseSha256") != sha256(body):
            reasons.append("direct_source_response_hash_mismatch")
    diagnostic = {
        "location": location,
        "endpoint": {"host": host, "path": path, "url": url},
        "method": entry.get("method"),
        "status": status,
        "complete": entry.get("complete", True),
        "lifecycle": entry.get("lifecycle"),
        "incomplete": entry.get("incomplete", False),
        "error": entry.get("error"),
        "responseShape": "nested" if response_shape_ok else "missing",
        "sourceFlowId": entry.get("sourceFlowId"),
        "sourceBindingId": entry.get("sourceBindingId"),
        "evidenceRefs": entry.get("evidenceRefs"),
        "sourceKind": source_kind,
        "sourceUrl": entry.get("sourceUrl"),
        "sourceFetchedAt": entry.get("sourceFetchedAt"),
        "sourceResponseSha256": entry.get("sourceResponseSha256"),
        "bodySource": body_source,
        "bodyBytes": len(body) if body is not None else 0,
        "bodySha256": sha256(body) if body is not None else None,
        "eligible": not reasons,
        "reasons": reasons,
    }
    return diagnostic


def candidate_entries(path: Path):
    """Yield replay entries and diagnostics without treating arbitrary JSON as valid."""
    if path.suffix.lower() not in {".json", ".jsonl"}:
        try:
            text = path.read_text(encoding="utf-8", errors="replace")
        except OSError as exc:
            return [{"location": str(path), "eligible": False, "reasons": ["evidence_read_error", str(exc)]}]
        return [{"location": str(path), "eligible": False,
                 "endpointMentioned": f"{HOST}{PATH}" in text,
                 "reasons": ["non_json_evidence_not_replay_archive"]}]
    try:
        value = read_json(path)
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
        return [{"location": "$", "parseError": f"{type(exc).__name__}: {exc}", "eligible": False, "reasons": ["json_parse_error"]}]
    found = []
    for location, obj in _iter_dicts(value):
        # Archive entries are the only accepted source shape.  Requiring both
        # URL and response keeps parent reports/logs useful diagnostics without
        # letting their summary fields become fixtures.
        if "url" in obj or "response" in obj or "sourceFlowId" in obj:
            if any(k in obj for k in ("url", "response", "sourceFlowId")):
                found.append(inspect_entry(obj, location=f"{path}:{location}"))
    if not found:
        found.append({"location": str(path), "eligible": False, "reasons": ["no_replay_entry"]})
    return found


def audit(paths):
    records = []
    for raw in paths:
        path = Path(raw).resolve()
        if path.is_dir():
            children = sorted(p for p in path.rglob("*") if p.is_file())
        else:
            children = [path]
        for child in children:
            records.extend(candidate_entries(child))
    eligible = [r for r in records if r.get("eligible") is True]
    return {
        "format": FORMAT,
        "endpoint": {"host": HOST, "path": PATH, "method": "GET"},
        "candidateCount": len(records),
        "eligibleCount": len(eligible),
        "eligible": eligible,
        "records": records,
        "decision": "fixture_available" if eligible else "missing_valid_response",
        "nextEvidence": [
            "A new closed complete capture of the exact endpoint with response bytes, status, headers/trailers and provenance.",
            "The response must be imported unchanged; overlay-only SearchAll JSON/gRPC assets do not satisfy this endpoint.",
        ] if not eligible else [],
        "runtimeBusinessAccepted": False,
    }


def _find_eligible(archive: Path):
    try:
        value = read_json(archive)
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ValueError(f"CAPTURE_ARCHIVE_JSON_REQUIRED: {exc}") from exc
    if not isinstance(value, dict) or value.get("version") != 1 or not isinstance(value.get("entries"), list):
        raise ValueError("NETWORK_REPLAY_ARCHIVE_REQUIRED")
    rows = [inspect_entry(entry, location=f"{archive}:$.entries[{i}]") for i, entry in enumerate(value["entries"]) if isinstance(entry, dict)]
    eligible = [row for row in rows if row["eligible"]]
    if len(eligible) != 1:
        raise ValueError("EXACT_SINGLE_COMPLETE_SEARCH_RESPONSE_REQUIRED: " + json.dumps({"eligible": len(eligible), "records": rows}, ensure_ascii=False, separators=(",", ":")))
    return value, eligible[0]


def import_archive(archive: Path, output: Path, case_id: str):
    if output.exists():
        raise FileExistsError(f"OUTPUT_EXISTS: {output}")
    value, eligible = _find_eligible(archive)
    output.mkdir(parents=True)
    copied = output / f"search-recommend-{case_id}.archive.json"
    shutil.copyfile(archive, copied)
    raw = copied.read_bytes()
    manifest = {
        "format": IMPORT_FORMAT,
        "caseId": case_id,
        "endpoint": {"host": HOST, "path": PATH, "method": "GET"},
        "archive": {"path": copied.name, "sha256": sha256(raw), "bytes": len(raw)},
        "entry": eligible,
        "sourceArchiveValue": value.get("version"),
        "sourceKind": eligible.get("sourceKind", value.get("sourceKind", "capture")),
        "runtimeBusinessAccepted": False,
        "requestRewrite": False,
        "responseBytesPreserved": True,
        "reviewRequired": [
            "Bind this archive to the intended frozen search input and platform.",
            "Run the existing business assertions in a new reviewed window; import does not prove UI, Wise, or billing acceptance.",
        ],
    }
    (output / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return manifest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    audit_parser = sub.add_parser("audit", help="scan JSON evidence for a valid exact-endpoint response")
    audit_parser.add_argument("paths", nargs="+", type=Path)
    audit_parser.add_argument("--output", type=Path, required=True)
    import_parser = sub.add_parser("import", aliases=["generate"], help="copy one validated replay archive unchanged")
    import_parser.add_argument("--archive", type=Path, required=True)
    import_parser.add_argument("--case-id", required=True)
    import_parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.command == "audit":
        report = audit(args.paths)
        args.output.parent.mkdir(parents=True, exist_ok=True)
        args.output.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        print(json.dumps({"decision": report["decision"], "candidateCount": report["candidateCount"], "eligibleCount": report["eligibleCount"]}, ensure_ascii=False))
        raise SystemExit(0 if report["eligibleCount"] else 65)
    manifest = import_archive(args.archive.resolve(), args.output.resolve(), args.case_id)
    print(json.dumps({"output": str(args.output.resolve()), "archiveSha256": manifest["archive"]["sha256"], "runtimeBusinessAccepted": False}, ensure_ascii=False))


if __name__ == "__main__":
    main()
