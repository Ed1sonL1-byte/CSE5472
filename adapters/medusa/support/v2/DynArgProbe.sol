// SPDX-License-Identifier: MIT
pragma solidity 0.8.36;

// DynArgProbe is independent of every scored target. Its setters expose each
// bounded v2 ABI shape while a tiny public state makes symbolic replay visible.
contract DynArgProbe {
    address public keeper;
    bytes32 public digest;

    constructor() {
        keeper = msg.sender;
        digest = keccak256("");
    }

    function setMembers(address[] memory values) public {
        if (values.length > 0) keeper = values[0];
    }

    function setUnsigneds(uint256[] memory values) public {
        digest = keccak256(abi.encode(values));
    }

    function setSigneds(int256[] memory values) public {
        digest = keccak256(abi.encode(values));
    }

    function setWords(bytes32[] memory values) public {
        digest = keccak256(abi.encode(values));
    }

    function setPayload(bytes memory value) public {
        digest = keccak256(value);
    }

    function setText(string memory value) public {
        digest = keccak256(bytes(value));
    }
}
