#!/usr/bin/env python3
"""Build a clean, manifest-verified CSE 5472 final submission ZIP archive.

Includes strictly allowlisted deliverables:
  1. Final Evaluation Report PDF (root: SeedBridge_Final_Evaluation_Report.pdf)
  2. Final Presentation Slides (root: SeedBridge_Final_Presentation.pptx & .pdf)
  3. Clean Code Artifact (src/, adapters/medusa/, fixtures/, configs/, scripts/, tests/)
  4. Usage, Reproducibility, Attribution & Related Work Documentation
  5. Compact Audited Public Evidence & Archive SHA-256 Sidecars

Excludes caches, raw runs, large tarballs/zips, unrelated coursework (e.g., lab6),
sync conflict copies (* 2.*, * 3.*), local virtualenvs, and DeFiHackLabs PoCs.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import stat
import subprocess
import sys
import zipfile
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]

CONFLICT_RE = re.compile(r" [2-9]\.[^/]+$| [2-9]$")
SKIP_DIR_NAMES = {
    ".git", ".venv", ".bin", ".pytest_cache", "__pycache__", "node_modules",
    "runs", "tmp", "out", "cache", "broadcast", "test-runs", "raw",
    "lab6", "defihacklabs-3fc50d028dd3",
}
SKIP_EXTENSIONS = {".pyc", ".pyo", ".tar", ".gz", ".zip", ".aux", ".log", ".out"}
SKIP_FILENAMES = {".DS_Store", "toolchain.local.json"}


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def is_excluded(rel: str, name: str) -> bool:
    if name in SKIP_FILENAMES:
        return True
    if CONFLICT_RE.search(name):
        return True
    parts = Path(rel).parts
    if any(p in SKIP_DIR_NAMES for p in parts):
        return True
    if Path(name).suffix.lower() in SKIP_EXTENSIONS:
        return True
    return False


def collect_tree(src_root: Path, arc_prefix: str, entries: dict[str, Path]) -> None:
    if not src_root.exists():
        raise FileNotFoundError(f"Missing required path: {src_root}")
    if src_root.is_file():
        entries[arc_prefix] = src_root
        return
    for path in sorted(src_root.rglob("*")):
        if not path.is_file() or path.is_symlink():
            continue
        rel = path.relative_to(src_root).as_posix()
        arc = f"{arc_prefix}/{rel}" if arc_prefix else rel
        if is_excluded(arc, path.name):
            continue
        entries[arc] = path


def git_head() -> str:
    try:
        return subprocess.check_output(
            ["git", "rev-parse", "HEAD"], cwd=ROOT, text=True
        ).strip()
    except Exception:
        return "unknown"


def check_no_placeholders() -> list[str]:
    issues: list[str] = []
    tex = ROOT / "delivery/overleaf/main.tex"
    if tex.is_file() and "RESERVED" in tex.read_text(errors="replace"):
        issues.append("delivery/overleaf/main.tex still contains RESERVED sections")
    slides_py = ROOT / "slides/build_final_presentation.py"
    if slides_py.is_file() and "PLACEHOLDER" in slides_py.read_text(errors="replace"):
        issues.append("slides/build_final_presentation.py still contains PLACEHOLDER slides")
    return issues


def build_entries() -> dict[str, Path]:
    entries: dict[str, Path] = {}

    # 1. Top-level deliverables right at archive root for immediate grader access
    top_deliverables = {
        "SeedBridge_Final_Evaluation_Report.pdf": ROOT / "output/pdf/seedbridge-final-evaluation-ccs.pdf",
        "SeedBridge_Final_Presentation.pptx": ROOT / "slides/SeedBridge_Final_Presentation.pptx",
        "SeedBridge_Final_Presentation.pdf": ROOT / "slides/SeedBridge_Final_Presentation.pdf",
    }
    for arc, src in top_deliverables.items():
        if not src.is_file() or src.stat().st_size == 0:
            raise FileNotFoundError(f"Missing or empty deliverable: {src}")
        entries[arc] = src

    # 2. Root project files & documentation
    for rel in [
        "README.md",
        "seedbridge",
        ".python-version",
        "pyproject.toml",
        "uv.lock",
        "STAGE4_ACCEPTANCE.md",
        "STAGE4_DEMO.md",
        "STAGE5_ACCEPTANCE.md",
        "delivery/USAGE_AND_REPRODUCIBILITY.md",
        "delivery/ATTRIBUTION.md",
        "delivery/RELATED_WORK.md",
        "delivery/CLAIM_MAP.md",
        "delivery/references.json",
        "delivery/FINAL_DELIVERABLES_CHECKLIST.md",
        "delivery/overleaf/main.tex",
        "delivery/overleaf/references.bib",
        "delivery/overleaf/figures/architecture.mmd",
        "slides/build_final_presentation.py",
        "artifacts/README.md",
    ]:
        p = ROOT / rel
        if p.is_file():
            entries[rel] = p

    # 3. Code artifact trees
    collect_tree(ROOT / "src/seedbridge", "src/seedbridge", entries)
    collect_tree(ROOT / "fixtures", "fixtures", entries)
    collect_tree(ROOT / "configs", "configs", entries)
    collect_tree(ROOT / "scripts", "scripts", entries)
    collect_tree(ROOT / "tests", "tests", entries)

    # Go adapter: top-level clean files + patches + support + required prebuilt overlays
    adapter_dir = ROOT / "adapters/medusa"
    for p in sorted(adapter_dir.iterdir()):
        if p.is_file() and not p.is_symlink() and not is_excluded(f"adapters/medusa/{p.name}", p.name):
            entries[f"adapters/medusa/{p.name}"] = p
    for subdir in ("patches", "support"):
        if (adapter_dir / subdir).is_dir():
            collect_tree(adapter_dir / subdir, f"adapters/medusa/{subdir}", entries)
    for rel_overlay in (
        ".patched/medusa-v1.5.1/compilation/platforms/prebuilt.go",
        ".patched/medusa-v1.5.1/compilation/supported_platforms.go",
    ):
        p = adapter_dir / rel_overlay
        if p.is_file():
            entries[f"adapters/medusa/{rel_overlay}"] = p

    # 4. Tracked archive SHA-256 sidecars (never large tarballs/zips)
    for sha_file in sorted((ROOT / "artifacts").glob("*.sha256")):
        entries[f"artifacts/{sha_file.name}"] = sha_file

    # 5. Compact public audited evidence bundles + Go adapter test fixture inputs
    for ev_name in (
        "stage2",
        "stage3",
        "stage4",
        "stage5",
        "stage6",
        "reentry-capability",
        "external-array",
        "external-two-input-safety",
        "external-bec",
        "external-controlled-study",
    ):
        ev_dir = ROOT / "evidence" / ev_name
        if ev_dir.is_dir():
            collect_tree(ev_dir, f"evidence/{ev_name}", entries)

    # Pinned upstream contracts, specs, forge-std, and native sequence fixtures used by Go adapter tests
    for rel_extra in (
        "evidence/external-two-input-safety/raw/full.native.json",
        "evidence/external-controlled-study/raw/full.native.json",
        "evidence/external-bec/raw/full.native.json",
        "evidence/external-40/pinned/smartbugs-230e64912347",
        "evidence/external-40/pinned/solidifi-benchmark-4b0573e1b3f7/LICENSE",
        "evidence/external-40/pinned/solidifi-benchmark-4b0573e1b3f7/buggy_contracts/Re-entrancy/buggy_1.sol",
        "evidence/external-40/pinned/solidifi-benchmark-4b0573e1b3f7/buggy_contracts/Overflow-Underflow/buggy_2.sol",
        "evidence/external-40/pinned/solidifi-benchmark-4b0573e1b3f7/buggy_contracts/Timestamp-Dependency/buggy_3.sol",
        "evidence/external-40/solidifi_v1/specs",
        "evidence/external-40/pilot/simple_dao/support",
        "evidence/external-40/source_review_v3/auction/support",
        "evidence/external-40/pilot/platypus/lib/forge-std",
        "evidence/targeted_v1/cases/personal_bank/spec.json",
    ):
        p = ROOT / rel_extra
        if p.exists():
            collect_tree(p, rel_extra, entries)

    return entries


def main() -> int:
    parser = argparse.ArgumentParser(description="Package clean CSE 5472 final submission ZIP")
    parser.add_argument(
        "--output",
        type=Path,
        default=ROOT / "output/SeedBridge_Final_Submission.zip",
        help="Destination ZIP path",
    )
    parser.add_argument(
        "--allow-draft",
        action="store_true",
        help="Allow packaging while evaluation sections/slides are still RESERVED placeholders",
    )
    args = parser.parse_args()

    issues = check_no_placeholders()
    if issues and not args.allow_draft:
        print("REFUSING TO PACKAGE FINAL SUBMISSION (pass --allow-draft for dry-run):", file=sys.stderr)
        for item in issues:
            print(f"  - {item}", file=sys.stderr)
        return 2

    entries = build_entries()
    manifest_files = []
    for arc in sorted(entries):
        src = entries[arc]
        manifest_files.append({
            "path": arc,
            "bytes": src.stat().st_size,
            "sha256": sha256_file(src),
        })

    manifest = {
        "schema_version": 1,
        "project": "SeedBridge (CSE 5472)",
        "owner": "Edison Li",
        "generated_utc": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "base_git_commit": git_head(),
        "draft_mode": bool(issues),
        "draft_warnings": issues,
        "required_deliverables": [
            "SeedBridge_Final_Evaluation_Report.pdf",
            "SeedBridge_Final_Presentation.pptx",
            "SeedBridge_Final_Presentation.pdf",
            "README.md",
            "delivery/USAGE_AND_REPRODUCIBILITY.md",
            "delivery/ATTRIBUTION.md",
        ],
        "file_count": len(manifest_files),
        "total_uncompressed_bytes": sum(f["bytes"] for f in manifest_files),
        "files": manifest_files,
    }

    args.output.parent.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(args.output, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=6) as zf:
        for arc in sorted(entries):
            src = entries[arc]
            info = zipfile.ZipInfo(arc)
            mode = stat.S_IMODE(src.stat().st_mode)
            info.external_attr = (mode & 0xFFFF) << 16
            info.compress_type = zipfile.ZIP_DEFLATED
            zf.writestr(info, src.read_bytes())
        zf.writestr(
            "SUBMISSION_MANIFEST.json",
            json.dumps(manifest, indent=2) + "\n",
        )

    zip_sha = sha256_file(args.output)
    print(f"Built {args.output}")
    print(f"  files: {len(manifest_files)} (+ SUBMISSION_MANIFEST.json)")
    print(f"  compressed_bytes: {args.output.stat().st_size:,}")
    print(f"  sha256: {zip_sha}")
    if issues:
        print("  NOTE: Built in --allow-draft mode (evaluation placeholders still present).")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
