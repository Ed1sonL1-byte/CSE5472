// SPDX-License-Identifier: MIT
pragma solidity 0.8.36;

import {Test} from "forge-std/Test.sol";

interface ISeedBridgeERC20Harness {
    function totalSupply() external view returns (uint256);
    function balanceOf(address account) external view returns (uint256);
    function allowance(address owner, address spender) external view returns (uint256);
}

interface IERC20ProbeHarness {
    function token() external view returns (address);
    function distributeFrom(address from, address to, uint256 amount) external returns (bool);
}

contract ERC20HarnessTest is Test {
    uint256 constant S0 = 1_000_000_000_000_000_000_000_000;
    address constant ACTOR = address(uint160(0x10000));
    address constant DEPLOYER = address(uint160(0x30000));
    address constant RECIPIENT = address(uint160(0x50000));
    address constant TARGET = {{TARGET_ADDRESS}};
    address constant TOKEN = {{ERC20_ADDRESS}};

    IERC20ProbeHarness probe = IERC20ProbeHarness(TARGET);
    ISeedBridgeERC20Harness token = ISeedBridgeERC20Harness(TOKEN);

    function _install() internal {
        bytes memory targetRuntime = hex"{{TARGET_RUNTIME_HEX}}";
        bytes memory tokenRuntime = hex"{{ERC20_RUNTIME_HEX}}";
        vm.etch(TARGET, targetRuntime);
        vm.etch(TOKEN, tokenRuntime);

        vm.store(TARGET, bytes32(uint256(0)), bytes32(uint256(uint160(TOKEN))));
        vm.store(TOKEN, bytes32(uint256(0)), bytes32(S0));
        vm.store(TOKEN, keccak256(abi.encode(DEPLOYER, uint256(1))), bytes32(S0));
        bytes32 ownerAllowance = keccak256(abi.encode(DEPLOYER, uint256(2)));
        vm.store(TOKEN, keccak256(abi.encode(TARGET, ownerAllowance)), bytes32(S0));

        assertEq(TARGET.codehash, keccak256(targetRuntime));
        assertEq(TOKEN.codehash, keccak256(tokenRuntime));
        assertEq(probe.token(), TOKEN);
        assertEq(token.totalSupply(), S0);
        assertEq(token.balanceOf(DEPLOYER), S0);
        assertEq(token.balanceOf(RECIPIENT), 0);
        assertEq(token.allowance(DEPLOYER, TARGET), S0);
    }

    function _exercise() internal {
        _install();

        vm.prank(ACTOR, ACTOR);
        (bool success, bytes memory returned) = TARGET.call(
            abi.encodeWithSelector(IERC20ProbeHarness.distributeFrom.selector, DEPLOYER, RECIPIENT, uint256(7))
        );
        assertTrue(success);
        assertTrue(abi.decode(returned, (bool)));
        assertEq(token.totalSupply(), S0);
        assertEq(token.balanceOf(DEPLOYER), S0 - 7);
        assertEq(token.balanceOf(RECIPIENT), 7);
        assertEq(token.allowance(DEPLOYER, TARGET), S0 - 7);

        vm.prank(ACTOR, ACTOR);
        (bool rejected,) = TARGET.call(
            abi.encodeWithSelector(IERC20ProbeHarness.distributeFrom.selector, DEPLOYER, RECIPIENT, S0 + 1)
        );
        assertFalse(rejected);
        assertEq(token.totalSupply(), S0);
        assertEq(token.balanceOf(DEPLOYER), S0 - 7);
        assertEq(token.balanceOf(RECIPIENT), 7);
        assertEq(token.allowance(DEPLOYER, TARGET), S0 - 7);
    }

    function test_standard_semantics() public {
        _exercise();
    }

    function check_standard_semantics() public {
        _exercise();
    }
}
