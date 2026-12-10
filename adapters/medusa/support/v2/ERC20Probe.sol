// SPDX-License-Identifier: MIT
pragma solidity 0.8.36;

interface IERC20ProbeToken {
    function transferFrom(address from, address to, uint256 amount) external returns (bool);
}

// ERC20Probe is independent of every scored target. It exercises the generic
// token harness exclusively through the standard transferFrom interface.
contract ERC20Probe {
    IERC20ProbeToken public token;

    constructor(address token_) {
        token = IERC20ProbeToken(token_);
    }

    function distributeFrom(address from, address to, uint256 amount) external returns (bool) {
        return token.transferFrom(from, to, amount);
    }
}
