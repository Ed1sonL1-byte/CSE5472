#!/usr/bin/env python3
"""Recompute the local reentry claim from raw Medusa, Halmos, and Foundry files."""

import argparse
import hashlib
import json
from pathlib import Path
import re

from eth_hash.auto import keccak


def load(path: Path):
    return json.loads(path.read_text())


def digest(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def require(test: bool, message: str) -> None:
    if not test:
        raise ValueError(message)


def foundry_state(path: Path, *, violation: bool) -> dict:
    results = load(path)
    tests = [test for name, suite in results.items()
             if name.endswith(":BridgeHarnessTest")
             for test_name, test in suite.get("test_results", {}).items()
             if test_name == "test_replay()"]
    require(len(tests) == 1 and tests[0]["status"] == "Success", "Foundry replay did not pass")
    logs = tests[0]["logs"]
    require(len(logs) == 2, "Foundry lacks one state and one nested-call event")
    signatures = ["BridgeStep(uint256,bool,uint256,uint256,uint256,bool,bool,uint256,uint256)",
                  "BridgeReentry(uint256,uint256,uint256)"]
    words = []
    for log, signature, count in zip(logs, signatures, (9, 3)):
        require(log["topics"] == ["0x" + keccak(signature.encode()).hex()], "Foundry event topic differs")
        data = log["data"]
        require(len(data) == 2 + 64 * count, "Foundry event length differs")
        words.append([int(data[2 + i * 64:2 + (i + 1) * 64], 16) for i in range(count)])
    index, success, allocated, paid, remaining, marker, property_read, block, timestamp = words[0]
    require(index == 0 and success == 1 and block == 2 and timestamp == 2,
            "Foundry call or context differs")
    holds = allocated == paid + remaining
    require(holds is (not violation) and marker == int(not holds)
            and property_read == int(holds), "Foundry property differs from arithmetic")
    require(words[1] == [0, 2, 1], "Foundry did not observe a nested callback")
    return {"observe": [str(allocated), str(paid), str(remaining), not holds],
            "property_holds": holds, "reentry_max_depth": "2", "reentry_callback_count": "1",
            "block": block, "timestamp": timestamp}


def native_state(path: Path, encoded_path: Path, expected: dict, prefix: dict) -> dict:
    observation, encoded = load(path), load(encoded_path)
    require(observation["status"] == "complete", "native Medusa did not complete")
    require(len(encoded["steps"]) == 2, "native input has wrong length")
    target = bytes.fromhex(encoded["steps"][0]["to"][2:])
    callback = "0x" + keccak(b"\xd6\x94" + target + b"\x01")[-20:].hex()
    require(observation["deployment"].get("callback", "").lower() == callback,
            "native callback deployment address differs")
    matches = [sequence for sequence in observation["sequences"]
               if sequence.get("medusa_hash") == encoded["medusa_hash"]
               and sequence.get("is_complete_sequence") is True]
    require(len(matches) == 1, "native candidate was not uniquely executed")
    sequence = matches[0]
    admission = sequence.get("admission_evidence", {})
    require(sequence.get("replayed_by_medusa") is True
            and sequence.get("admitted_for_mutation") is True
            and admission.get("native_input_hash_matched") is True
            and admission.get("full_sequence_executed") is True
            and admission.get("shrink_requests") == 0,
            "native execution or mutation admission is missing")
    steps = sequence["steps"]
    require(len(steps) == 2, "native executed step count differs")
    for actual, wanted in zip(steps, encoded["steps"]):
        for key in ("from", "to", "value", "calldata"):
            require(str(actual[key]).lower() == str(wanted[key]).lower(), f"native {key} differs")
        require(actual["status"] == "success" and actual["invariant_holds"] is True,
                "native execution or structure failed")
        require(actual["observer_state_unchanged"] is True
                and actual["state_root_before_observer"] == actual["state_root_after_observer"],
                "native observer changed state")
        p, q, r, marker = actual["observe"]
        holds = int(p) == int(q) + int(r)
        require(marker is (not holds) and actual["property_holds"] is holds,
                "native property differs from independent arithmetic")
    for key in ("from", "to", "value", "calldata", "observe", "property_holds",
                "block_number", "block_timestamp"):
        require(steps[0][key] == prefix[key], f"native prefix {key} differs")
    require(steps[0]["reentry_max_depth"] == "0" and steps[0]["reentry_callback_count"] == "0",
            "prefix already ran a callback")
    last = steps[1]
    for native_key, foundry_key in (("observe", "observe"), ("property_holds", "property_holds"),
                                    ("reentry_max_depth", "reentry_max_depth"),
                                    ("reentry_callback_count", "reentry_callback_count")):
        require(last[native_key] == expected[foundry_key], f"native {native_key} differs from Foundry")
    require(last["block_number"] == expected["block"]
            and last["block_timestamp"] == expected["timestamp"], "native context differs")
    return {"medusa_hash": sequence["medusa_hash"], "before": steps[0]["observe"],
            "after": last["observe"], "property_holds": last["property_holds"],
            "max_depth": last["reentry_max_depth"], "callback_count": last["reentry_callback_count"],
            "callback_address": callback, "admitted_for_mutation": True}


def audit(run: Path) -> dict:
    plans = sorted(run.glob("prefix-*-plan-*"))
    require(len(plans) >= 1, "no query plan exists")
    confirmed = []
    warmup = load(run / "warmup/observation.json")
    for plan in plans:
        manifest = load(plan / "symbolic/manifest.json")
        source_digest = manifest["source_native_digest"]
        sources = [sequence for sequence in warmup["sequences"]
                   if sequence["native_digest"] == source_digest
                   and sequence["native_path"] == manifest["source_native_path"]]
        relative_native = Path("warmup/observation.native") / Path(manifest["source_native_path"]).name
        require(len(sources) == 1 and digest(run / relative_native) == source_digest,
                "prefix is not a hashed Medusa execution record")
        prefix = sources[0]["steps"][-1]
        require(prefix["signature"] == "open()" and prefix["observe"] == ["100", "0", "100", False]
                and prefix["property_holds"] is True, "source prefix is not safe and ready")
        relative_source = Path("symbolic/src") / Path(manifest["fixture_source_path"]).name
        require(digest(plan / relative_source) == manifest["fixture_source_sha256"],
                "generated fixture source hash differs")
        result_files = list((plan / "solve").glob("halmos-*/result.json"))
        require(len(result_files) == 1, "Halmos raw result is missing")
        halmos = load(result_files[0])
        tests = next(iter(halmos["test_results"].values()))
        require(halmos["exitcode"] == 1 and len(tests) == 1
                and tests[0]["name"] == "check_suffix(uint256)" and tests[0]["exitcode"] == 1,
                "Halmos did not solve the declared one-input query")
        for model in tests[0]["models"]:
            if model.get("is_valid") is not True:
                continue
            variables = model["model"]
            require(len(variables) == 1, "Halmos model has extra variables")
            name, variable = next(iter(variables.items()))
            require(re.fullmatch(r"p_arg0_uint256_[0-9a-f]+_[0-9]+", name) is not None
                    and variable["full_name"] == name
                    and variable["variable_name"] == "arg0"
                    and variable["solidity_type"] == "uint256"
                    and variable["smt_type"] == "BitVec 256"
                    and variable["size_bits"] == 256, "Halmos model type differs")
            value = variable["value"]
            require(type(value) is int and 0 <= value < 2**256, "Halmos model value is invalid")
            for candidate in sorted(plan.glob("candidate-*")):
                flawed_encoded = load(candidate / "flawed-native/decoded.json")
                calldata = flawed_encoded["steps"][1]["calldata"]
                if calldata[10:] != f"{value:064x}":
                    continue
                flawed_foundry = foundry_state(candidate / "flawed-replay/forge-replay.json", violation=True)
                repaired_foundry = foundry_state(candidate / "repaired-replay/forge-replay.json", violation=False)
                flawed = native_state(candidate / "flawed-native/observed/observation.json",
                                      candidate / "flawed-native/decoded.json", flawed_foundry, prefix)
                repaired = native_state(candidate / "repaired-native/observed/observation.json",
                                        candidate / "repaired-native/decoded.json", repaired_foundry, prefix)
                require(flawed["before"] == repaired["before"] and flawed["after"] != repaired["after"],
                        "defect and repair do not share the same initial state")
                confirmed.append({"model_arg0": str(value), "source_native_digest": source_digest,
                                  "source_native_path": str(relative_native),
                                  "flawed": flawed, "repaired": repaired,
                                  "raw_files": {"halmos": str(result_files[0].relative_to(run)),
                                                "flawed_foundry": str((candidate / "flawed-replay/forge-replay.json").relative_to(run)),
                                                "flawed_native": str((candidate / "flawed-native/observed/observation.json").relative_to(run)),
                                                "repaired_foundry": str((candidate / "repaired-replay/forge-replay.json").relative_to(run)),
                                                "repaired_native": str((candidate / "repaired-native/observed/observation.json").relative_to(run))}})
    require(len(confirmed) == 1, "expected exactly one independently confirmed reentry candidate")
    return {"schema_version": 1, "status": "verified", "run": str(run),
            "first_violation_call_index": 1, "confirmed": confirmed}


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("run", type=Path)
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    result = audit(args.run.resolve())
    if args.output:
        args.output.parent.mkdir(parents=True, exist_ok=True)
        args.output.write_text(json.dumps(result, indent=2, sort_keys=True) + "\n")
    print(json.dumps({"status": result["status"], "model_arg0": result["confirmed"][0]["model_arg0"]}))
