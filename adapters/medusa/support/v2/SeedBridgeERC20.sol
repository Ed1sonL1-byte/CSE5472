// SPDX-License-Identifier: MIT
pragma solidity 0.8.36;

// SeedBridgeERC20 implements only standard ERC20 accounting. It contains no
// target-specific addresses, return-value exceptions, callbacks, or mint path.
contract SeedBridgeERC20 {
    string public constant name = "SeedBridge ERC20";
    string public constant symbol = "SB20";
    uint8 public constant decimals = 18;

    uint256 public totalSupply;
    mapping(address => uint256) public balanceOf;
    mapping(address => mapping(address => uint256)) public allowance;

    event Transfer(address indexed from, address indexed to, uint256 value);
    event Approval(address indexed owner, address indexed spender, uint256 value);

    constructor(uint256 initialSupply) {
        totalSupply = initialSupply;
        balanceOf[msg.sender] = initialSupply;
        emit Transfer(address(0), msg.sender, initialSupply);
    }

    function transfer(address to, uint256 amount) external returns (bool) {
        _transfer(msg.sender, to, amount);
        return true;
    }

    function approve(address spender, uint256 amount) external returns (bool) {
        allowance[msg.sender][spender] = amount;
        emit Approval(msg.sender, spender, amount);
        return true;
    }

    function transferFrom(address from, address to, uint256 amount) external returns (bool) {
        uint256 permitted = allowance[from][msg.sender];
        require(permitted >= amount, "ERC20: insufficient allowance");
        allowance[from][msg.sender] = permitted - amount;
        emit Approval(from, msg.sender, permitted - amount);
        _transfer(from, to, amount);
        return true;
    }

    function _transfer(address from, address to, uint256 amount) internal {
        require(to != address(0), "ERC20: zero recipient");
        uint256 available = balanceOf[from];
        require(available >= amount, "ERC20: insufficient balance");
        balanceOf[from] = available - amount;
        balanceOf[to] += amount;
        emit Transfer(from, to, amount);
    }
}
