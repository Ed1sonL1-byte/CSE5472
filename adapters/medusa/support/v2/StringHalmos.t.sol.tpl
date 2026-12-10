// SPDX-License-Identifier: MIT
pragma solidity 0.8.36;
import {Test} from "forge-std/Test.sol";

interface IDynArgStringProbe {
    function digest() external view returns (bytes32);
    function setText(string memory value) external;
}

contract StringHalmosTest is Test {
    address constant ACTOR = address(uint160(0x10000));
    address constant DEPLOYER = address(uint160(0x30000));
    address constant TARGET = address(0xA647ff3c36cFab592509E13860ab8c4F28781a66);
    bytes32 constant EMPTY_DIGEST = keccak256("");
    IDynArgStringProbe probe = IDynArgStringProbe(TARGET);

    function _install() internal {
        bytes memory runtime = hex"{{RUNTIME_HEX}}";
        vm.etch(TARGET, runtime);
        vm.store(TARGET, bytes32(uint256(0)), bytes32(uint256(uint160(DEPLOYER))));
        vm.store(TARGET, bytes32(uint256(1)), EMPTY_DIGEST);
        assertEq(TARGET.codehash, keccak256(runtime));
        assertEq(probe.digest(), EMPTY_DIGEST);
    }

    {{CHECK_FUNCTION}}
}
