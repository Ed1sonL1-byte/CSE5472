// SPDX-License-Identifier: MIT
pragma solidity 0.8.36;
import {ReentryFlawed} from "../src/ReentryFlawed.sol";

contract ReentryFlawedTest {
    function testKnownReentryViolatesConservation() public {
        ReentryFlawed ledger = new ReentryFlawed();
        ledger.open();
        ledger.withdraw(10);
        (uint256 allocated, uint256 paid, uint256 remaining, bool violation) = ledger.observe();
        assert(allocated == 100 && paid == 20 && remaining == 90);
        assert(allocated != paid + remaining && violation);
        assert(ledger.maxDepth() == 2 && ledger.callbackCount() == 1);
        assert(ledger.invariantHolds());
    }

    function testOrdinaryInputs() public {
        ReentryFlawed ledger = new ReentryFlawed();
        ledger.withdraw(10);
        assert(ledger.propertyHolds());
        ledger.open();
        ledger.withdraw(0);
        ledger.withdraw(101);
        (uint256 allocated, uint256 paid, uint256 remaining,) = ledger.observe();
        assert(allocated == 100 && paid == 0 && remaining == 100);
        assert(ledger.callbackCount() == 0);
    }

    function testFullAllocationRemainsObservableAsAPropertyViolation() public {
        ReentryFlawed ledger = new ReentryFlawed();
        ledger.open();
        ledger.withdraw(100);
        (uint256 allocated, uint256 paid, uint256 remaining, bool violation) = ledger.observe();
        assert(allocated == 100 && paid == 200 && remaining == 0);
        assert(violation && !ledger.propertyHolds() && ledger.invariantHolds());
        assert(ledger.maxDepth() == 2 && ledger.callbackCount() == 1);
    }
}
