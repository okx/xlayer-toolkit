// SPDX-License-Identifier: UNLICENSED
pragma solidity ^0.8.13;

import {Test} from "forge-std/Test.sol";
import {PQAccount} from "../src/PQAccount.sol";

contract PQAccountTest is Test {
    PQAccount internal account;
    address internal constant ML_DSA = address(0x786C617965720000000000000000000000000100);
    address internal constant SLH_DSA = address(0x786C617965720000000000000000000000000101);
    bytes32 internal constant DIGEST = keccak256("benchmark message");

    function setUp() public {
        account = new PQAccount();
    }

    function testMlDsaForwardsCalldataKeyAndCountsSuccess() public {
        bytes memory pk = _bytes(1952, 0xa1);
        bytes memory sig = _bytes(3309, 0x51);
        account.register(3, pk);
        assertEq(account.pubkeyHashes(3), keccak256(pk));
        bytes memory input = abi.encodePacked(pk, sig, DIGEST);
        vm.mockCall(ML_DSA, input, abi.encode(uint256(1)));
        vm.expectCall(ML_DSA, input);
        account.executeMlDsa(3, DIGEST, pk, sig);
        account.executeMlDsa(3, DIGEST, pk, sig);
        assertEq(account.executed(3), 2);
        assertEq(account.executed(4), 0);
    }

    function testSlhDsaKeepsPrecompileFieldOrder() public {
        bytes memory pk = _bytes(32, 0xa1);
        bytes memory sig = _bytes(7856, 0x51);
        account.register(1, pk);
        bytes memory input = abi.encodePacked(pk, DIGEST, sig);
        vm.mockCall(SLH_DSA, input, abi.encode(uint256(1)));
        vm.expectCall(SLH_DSA, input);
        account.executeSlhDsa(1, DIGEST, pk, sig);
        assertEq(account.executed(1), 1);
    }

    function testDifferentPublicKeyCannotUseRegisteredId() public {
        account.register(0, _bytes(1952, 0xa1));
        vm.expectRevert(PQAccount.InvalidPublicKey.selector);
        account.executeMlDsa(0, DIGEST, _bytes(1952, 0xa2), _bytes(3309, 0x51));
        assertEq(account.executed(0), 0);
    }

    function testUnregisteredIdRejected() public {
        vm.expectRevert(PQAccount.InvalidPublicKey.selector);
        account.executeMlDsa(99, DIGEST, _bytes(1952, 0xa1), _bytes(3309, 0x51));
    }

    function testRegisteredWrongLengthKeyRejected() public {
        bytes memory pk = _bytes(1951, 0xa1);
        account.register(0, pk);
        vm.expectRevert(PQAccount.InvalidPublicKey.selector);
        account.executeMlDsa(0, DIGEST, pk, _bytes(3309, 0x51));
        pk = _bytes(31, 0xa1);
        account.register(1, pk);
        vm.expectRevert(PQAccount.InvalidPublicKey.selector);
        account.executeSlhDsa(1, DIGEST, pk, _bytes(7856, 0x51));
    }

    function testReRegistrationInvalidatesPreviousKey() public {
        bytes memory pk = _bytes(1952, 0xa1);
        account.register(0, pk);
        account.register(0, _bytes(1952, 0xa2));
        vm.expectRevert(PQAccount.InvalidPublicKey.selector);
        account.executeMlDsa(0, DIGEST, pk, _bytes(3309, 0x51));
    }

    function testInvalidSignatureDoesNotIncrement() public {
        bytes memory pk = _bytes(1952, 0xa1);
        bytes memory sig = _bytes(3309, 0x51);
        account.register(0, pk);
        vm.mockCall(ML_DSA, abi.encodePacked(pk, sig, DIGEST), abi.encode(uint256(0)));
        vm.expectRevert(PQAccount.InvalidSignature.selector);
        account.executeMlDsa(0, DIGEST, pk, sig);
        assertEq(account.executed(0), 0);
    }

    function testMissingPrecompileDoesNotIncrement() public {
        bytes memory pk = _bytes(1952, 0xa1);
        account.register(0, pk);
        vm.expectRevert(PQAccount.InvalidSignature.selector);
        account.executeMlDsa(0, DIGEST, pk, _bytes(3309, 0x51));
        assertEq(account.executed(0), 0);
    }

    function testRevertingPrecompileDoesNotIncrement() public {
        bytes memory pk = _bytes(1952, 0xa1);
        bytes memory sig = _bytes(3309, 0x51);
        account.register(0, pk);
        vm.mockCallRevert(ML_DSA, abi.encodePacked(pk, sig, DIGEST), bytes("failed"));
        vm.expectRevert(PQAccount.InvalidSignature.selector);
        account.executeMlDsa(0, DIGEST, pk, sig);
        assertEq(account.executed(0), 0);
    }

    function _bytes(uint256 length, bytes1 value) private pure returns (bytes memory data) {
        data = new bytes(length);
        for (uint256 i; i < length; i++) {
            data[i] = value;
        }
    }
}
