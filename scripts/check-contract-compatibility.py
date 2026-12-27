"""Compare the public Engine, CLI and MCP surface with a reviewed Git revision."""
import argparse
import json
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[1]
SCHEMA = "contracts/generated/schema.json"


def wire_shape(value):
    """Ignore documentation while preserving fields actually named description."""
    if isinstance(value, list):
        return [wire_shape(item) for item in value]
    if not isinstance(value, dict):
        return value
    result = {}
    for key, item in value.items():
        if key == "description" and isinstance(item, str):
            continue
        if key == "required" and isinstance(item, list):
            item = sorted(item)
        result[key] = wire_shape(item)
    return result


def check(previous, current):
    errors = []
    if current["protocolVersion"] != previous["protocolVersion"]:
        errors.append("protocolVersion changed; review the protocol migration")
    for section in ("$defs", "x-methods", "x-device-operations", "x-input-operations"):
        for name, old in previous[section].items():
            new = current[section].get(name)
            if new is None:
                errors.append(f"{section}.{name} removed")
                continue
            expected, actual = wire_shape(old), wire_shape(new)
            if section == "x-methods":
                # Allow new optional top-level arguments. Existing types, required
                # arguments, results, authority and dispatch names stay pinned.
                old_params = expected.get("params", {}).get("properties", {})
                new_params = actual.get("params", {}).get("properties", {})
                for added in new_params.keys() - old_params.keys():
                    del new_params[added]
            if actual != expected:
                errors.append(f"{section}.{name} changed")
    return errors


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("base", help="Base commit or published tag")
    args = parser.parse_args()
    revision = subprocess.check_output(
        ["git", "rev-parse", "--verify", "--end-of-options", args.base + "^{commit}"],
        cwd=ROOT, text=True,
    ).strip()
    previous = json.loads(subprocess.check_output(["git", "show", revision + ":" + SCHEMA], cwd=ROOT))
    current = json.loads((ROOT / SCHEMA).read_text())
    errors = check(previous, current)
    if errors:
        raise SystemExit("Contract changes against " + revision + ":\n" + "\n".join(errors))
    print(f"Checked {len(previous['x-methods'])} methods against {revision}")


if __name__ == "__main__":
    main()
