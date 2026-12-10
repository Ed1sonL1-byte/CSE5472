#!/usr/bin/env python3
"""Zero-dependency verifier for an extracted SeedBridge final submission ZIP."""

from __future__ import annotations

import hashlib
import json
import re
import sys
from pathlib import Path

CONFLICT_RE = re.compile(r" [2-9]\.[^/]+$| [2-9]$")
FORBIDDEN_SEGMENTS = {"lab6", ".git", ".venv", "__pycache__", "defihacklabs-3fc50d028dd3"}


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def verify(root: Path) -> dict:
    errors: list[str] = []
    manifest_path = root / "SUBMISSION_MANIFEST.json"
    if not manifest_path.is_file():
        return {"status": "failed", "errors": ["Missing SUBMISSION_MANIFEST.json"]}

    manifest = json.loads(manifest_path.read_text())
    expected = {item["path"]: item for item in manifest.get("files", [])}

    for req in manifest.get("required_deliverables", []):
        p = root / req
        if not p.is_file() or p.stat().st_size == 0:
            errors.append(f"Missing or empty required deliverable: {req}")

    actual_paths: set[str] = set()
    for p in sorted(root.rglob("*")):
        rel = p.relative_to(root).as_posix()
        if p.is_symlink():
            errors.append(f"Disallowed symlink: {rel}")
            continue
        if p.is_dir():
            continue
        if rel == "SUBMISSION_MANIFEST.json":
            continue
        actual_paths.add(rel)
        if any(seg in FORBIDDEN_SEGMENTS for seg in Path(rel).parts):
            errors.append(f"Forbidden path present: {rel}")
        if CONFLICT_RE.search(p.name):
            errors.append(f"Sync conflict backup file present: {rel}")

    for missing in sorted(set(expected) - actual_paths):
        errors.append(f"Missing file from manifest: {missing}")
    for extra in sorted(actual_paths - set(expected)):
        errors.append(f"Unexpected extra file not in manifest: {extra}")

    for rel, meta in expected.items():
        p = root / rel
        if not p.is_file():
            continue
        if p.stat().st_size != meta["bytes"]:
            errors.append(f"Size mismatch for {rel}: expected {meta['bytes']}, got {p.stat().st_size}")
        elif sha256_file(p) != meta["sha256"]:
            errors.append(f"SHA-256 mismatch for {rel}")

    return {
        "status": "passed" if not errors else "failed",
        "draft_mode": manifest.get("draft_mode", False),
        "verified_files": len(expected),
        "required_deliverables_ok": not any("required deliverable" in e for e in errors),
        "error_count": len(errors),
        "errors": errors,
    }


def main() -> int:
    root = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else Path.cwd()
    result = verify(root)
    print(json.dumps(result, indent=2))
    return 0 if result["status"] == "passed" else 1


if __name__ == "__main__":
    raise SystemExit(main())
