// SPDX-License-Identifier: MIT
pragma solidity 0.8.36;
import {Test} from "forge-std/Test.sol";

interface IDynArgBytes32Probe {
    function digest() external view returns (bytes32);
    function setWords(bytes32[] memory values) external;
}

contract Bytes32ArrayHalmosTest is Test {
    address constant ACTOR = address(uint160(0x10000));
    address constant DEPLOYER = address(uint160(0x30000));
    address constant TARGET = address(0xA647ff3c36cFab592509E13860ab8c4F28781a66);
    IDynArgBytes32Probe probe = IDynArgBytes32Probe(TARGET);

    function _install(bytes32 initialDigest) internal {
        bytes memory runtime = hex"{{RUNTIME_HEX}}";
        vm.etch(TARGET, runtime);
        vm.store(TARGET, bytes32(uint256(0)), bytes32(uint256(uint160(DEPLOYER))));
        vm.store(TARGET, bytes32(uint256(1)), initialDigest);
        assertEq(TARGET.codehash, keccak256(runtime));
    }

    {{CHECK_FUNCTION}}
}
