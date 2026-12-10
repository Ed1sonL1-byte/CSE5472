// SPDX-License-Identifier: MIT
pragma solidity 0.8.36;

interface IReentryLedgerFlawed {
    function withdraw(uint256 amount) external;
}

/// @notice Inert callback. It transfers no tokens or ETH.
contract ReentryCallbackFlawed {
    address public ledger;
    bool private insideCallback;
    uint256 public callbackCount;

    constructor() { ledger = msg.sender; }

    function onWithdrawal(uint256 amount) external {
        require(msg.sender == ledger, "ledger only");
        if (insideCallback) return;
        insideCallback = true;
        callbackCount += 1;
        IReentryLedgerFlawed(ledger).withdraw(amount);
        insideCallback = false;
    }
}

/// @notice An integer ledger with a stale-balance write after an external callback.
contract ReentryFlawed {
    uint256 private allocated;
    uint256 private paid;
    uint256 private remaining;
    uint256 private currentDepth;
    uint256 public maxDepth;
    ReentryCallbackFlawed public callback;

    constructor() { callback = new ReentryCallbackFlawed(); }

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
        uint256 oldRemaining = remaining;
        callback.onWithdrawal(amount);
        // Defect: the nested withdrawal has already changed remaining.
        // This write discards that change while both payouts remain recorded.
        remaining = oldRemaining - amount;
        paid += amount;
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
