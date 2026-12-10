pragma solidity 0.8.36;

// Toy storage word used only to test the generic slot observer.
// It is not one of the scored contracts.
contract SlotKeeperProbe {
    address public keeper;

    constructor() {
        keeper = msg.sender;
    }

    function overwrite(address next) public {
        keeper = next;
    }
}
