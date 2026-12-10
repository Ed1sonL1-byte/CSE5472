"""Actual nested callback through Medusa, Halmos, and fresh Foundry replay."""

import os
from pathlib import Path
import subprocess
import sys

import pytest

from seedbridge.config import ROOT, RunConfig
from seedbridge.stage5_pipeline import run_stage5_mechanism


pytestmark = [pytest.mark.integration, pytest.mark.skipif(
    os.environ.get("SEEDBRIDGE_INTEGRATION") != "1",
    reason="set SEEDBRIDGE_INTEGRATION=1 to run native tools")]


def test_reentry_candidate_and_repair_are_independently_auditable(tmp_path: Path):
    run = tmp_path / "reentry"
    report = run_stage5_mechanism(
        RunConfig("reentry_flawed", seed=1, warmup_tests=100, max_prefixes=3,
                  process_timeout=90, total_solve_timeout=180), run, suffix_length=1)
    assert report["status"] == "safety_confirmed", report.get("error")
    assert report["confirmed"]["classification"] == "single_step_counterexample"
    audit = subprocess.run([sys.executable, str(ROOT / "scripts/audit-reentry.py"),
                            str(run), "--output", str(tmp_path / "audit.json")],
                           cwd=ROOT, capture_output=True, text=True, timeout=30)
    assert audit.returncode == 0, audit.stderr
    assert (tmp_path / "audit.json").is_file()
