"""Synthetic trace rejection tests; real tool executions live in evidence/reentry-capability."""

from copy import deepcopy

import pytest
from eth_hash.auto import keccak

from seedbridge.replay import _decode_bridge_steps, BRIDGE_REENTRY_EVENT, BRIDGE_STEP_EVENT
from seedbridge.safety import accounting_state, checked_state
from seedbridge.config import get_scenario
from seedbridge.harness import _normalize_prefix, _prefix_lines


def _event(signature: str, values: list[int]) -> dict:
    return {"topics": ["0x" + keccak(signature.encode()).hex()],
            "data": "0x" + "".join(f"{value:064x}" for value in values)}


def test_reentry_replay_decodes_independent_state_and_nested_call_evidence():
    call = {"signature": "withdraw(uint256)", "selector": "0x2e1a7d4d",
            "argument": "32", "actor": "0x" + "01" * 20, "value": "0",
            "actual_block": "2", "actual_timestamp": "2"}
    logs = [_event(BRIDGE_STEP_EVENT, [0, 1, 100, 64, 68, 1, 0, 2, 2]),
            _event(BRIDGE_REENTRY_EVENT, [0, 2, 1])]
    decoded = _decode_bridge_steps(logs, "reentry_flawed", [call])
    assert decoded[0]["independent_state"]["property_holds"] is False
    assert decoded[0]["reentry_max_depth"] == "2"
    assert decoded[0]["reentry_callback_count"] == "1"

    changed = deepcopy(logs)
    changed[1] = _event(BRIDGE_REENTRY_EVENT, [0, 1, 1])
    with pytest.raises(ValueError, match="depth"):
        _decode_bridge_steps(changed, "reentry_flawed", [call])

    changed = deepcopy(logs)
    changed[0] = _event(BRIDGE_STEP_EVENT, [0, 1, 100, 64, 36, 1, 0, 2, 2])
    with pytest.raises(ValueError, match="property"):
        _decode_bridge_steps(changed, "reentry_flawed", [call])


def test_large_real_overpayment_is_a_violation_instead_of_an_observer_error():
    state = checked_state("reentry_flawed", ["100", "200", "0", True])
    assert state is not None and state["property_holds"] is False
    with pytest.raises(ValueError):
        accounting_state(["100", "200", "0", True])


def test_reentry_prefix_checks_callback_history_as_well_as_ledger_projection():
    scenario = get_scenario("reentry_flawed")
    prefix = {"deployer": scenario.deployer, "steps": [{
        "from": scenario.actor, "to": "0x" + "22" * 20,
        "calldata": "0x" + keccak(b"open()")[:4].hex(), "value": "0",
        "actual_block": "2", "actual_timestamp": "2", "status": "success",
        "observe": ["100", "0", "100", False], "property_holds": True,
        "invariant_holds": True, "reentry_max_depth": "0",
        "reentry_callback_count": "0"}]}
    normalized = _normalize_prefix("reentry_flawed", prefix)
    lines = _prefix_lines(normalized["steps"], False, True)
    assert "target.maxDepth() == 0" in lines
    assert "target.callbackCount() == 0" in lines
    altered = deepcopy(prefix)
    altered["steps"][0]["reentry_callback_count"] = "2"
    with pytest.raises(ValueError, match="counters exceed"):
        _normalize_prefix("reentry_flawed", altered)
