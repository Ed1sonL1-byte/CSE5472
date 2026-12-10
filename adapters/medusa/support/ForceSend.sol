// SPDX-License-Identifier: UNLICENSED
pragma solidity ^0.5.17;

/// ForceSend gives its entire deployment value to `recipient` by
/// selfdestructing in the constructor, which bypasses the recipient's payable
/// check. It is adapter infrastructure for declared third-party funds and is
/// never part of a target.
contract ForceSend {
    constructor(address payable recipient) public payable {
        selfdestruct(recipient);
    }
}
