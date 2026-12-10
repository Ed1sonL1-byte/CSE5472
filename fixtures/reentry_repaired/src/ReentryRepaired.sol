// SPDX-License-Identifier: MIT
pragma solidity 0.8.36;

interface IReentryLedgerRepaired {
    function withdraw(uint256 amount) external;
}

/// @notice Same one-shot callback and interface as the flawed version.
contract ReentryCallbackRepaired {
    address public ledger;
    bool private insideCallback;
    uint256 public callbackCount;

    constructor() { ledger = msg.sender; }

    function onWithdrawal(uint256 amount) external {
        require(msg.sender == ledger, "ledger only");
        if (insideCallback) return;
        insideCallback = true;
        callbackCount += 1;
        IReentryLedgerRepaired(ledger).withdraw(amount);
        insideCallback = false;
    }
}

contract ReentryRepaired {
    uint256 private allocated;
    uint256 private paid;
    uint256 private remaining;
    uint256 private currentDepth;
    uint256 public maxDepth;
    ReentryCallbackRepaired public callback;

    constructor() { callback = new ReentryCallbackRepaired(); }

    function open() external {
        if (allocated != 0) return;
        allocated = 100;
        remaining = 100;
    }

    function withdraw(uint256 amount) external {
        currentDepth += 1;
        if (currentDepth > maxDepth) maxDepth = currentDepth;
        if (allocated == 0 || amount == 0 || amount > remaining) {
            currentDepth -= 1;
            return;
        }
        // Repair: commit the ledger change before invoking untrusted code.
        remaining -= amount;
        paid += amount;
        callback.onWithdrawal(amount);
        currentDepth -= 1;
    }

    function callbackCount() external view returns (uint256) {
        return callback.callbackCount();
    }

    function propertyHolds() public view returns (bool) {
        return allocated == paid + remaining;
    }

    function observe() external view returns (uint256, uint256, uint256, bool) {
        return (allocated, paid, remaining, !propertyHolds());
    }

    function invariantHolds() external view returns (bool) {
        return allocated <= 100 && paid <= 200 && remaining <= 100 && currentDepth == 0;
    }
}
