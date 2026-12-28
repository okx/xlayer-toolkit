// SPDX-License-Identifier: MIT
pragma solidity ^0.8.29;

import {Test} from "forge-std/Test.sol";
import {EntryPoint} from "account-abstraction/core/EntryPoint.sol";
import {PackedUserOperation} from "account-abstraction/interfaces/PackedUserOperation.sol";
import {IAccountExecute} from "account-abstraction/interfaces/IAccountExecute.sol";
import {MessageHashUtils} from "@openzeppelin/contracts/utils/cryptography/MessageHashUtils.sol";
import {Call} from "wallet/Types.sol";
import {BenchEnvironment} from "../src/BenchEnvironment.sol";
import {MLDSAStorageValidator} from "../src/MLDSAValidators.sol";

contract HandleOpsTest is Test {
    address constant EP = 0x0000000071727De22E5E9d8BAf0edAc6f37da032;
    address constant PQ = 0x786C617965720000000000000000000000000100;
    BenchEnvironment env;
    EntryPoint entryPoint;

    function setUp() public {
        EntryPoint implementation = new EntryPoint();
        vm.etch(EP, address(implementation).code);
        entryPoint = EntryPoint(payable(EP));
        vm.deal(address(this), 10 ether);
        env = new BenchEnvironment();
    }
    receive() external payable {}

    function key() internal pure returns (bytes memory pk) {
        pk = new bytes(1952);
        for (uint256 i; i < pk.length; ++i) {
            pk[i] = bytes1(uint8(i));
        }
    }

    function operation(bool stored, uint256 index) internal returns (PackedUserOperation memory op) {
        bytes memory pk = key();
        bytes[] memory keys = new bytes[](1);
        keys[0] = pk;
        env.createAccounts{value: 1 ether}(index, keys, stored, 1 ether);
        op.sender = env.account(keccak256(pk), index, stored);
        Call[] memory calls = new Call[](1);
        calls[0] = Call(address(env.target()), 0, abi.encodeCall(env.target().mint, (1)));
        op.callData = abi.encodePacked(IAccountExecute.executeUserOp.selector, abi.encode(calls));
        op.accountGasLimits = bytes32((uint256(1000000) << 128) | uint256(300000));
        op.preVerificationGas = 200000;
        op.gasFees = bytes32((uint256(1 gwei) << 128) | uint256(2 gwei));
        bytes memory sig = new bytes(3309);
        bytes memory payload = stored ? sig : abi.encodePacked(pk, sig);
        op.signature = abi.encodePacked(keccak256(pk), uint48(0), payload);
        bytes32 message = MessageHashUtils.toEthSignedMessageHash(
            keccak256(abi.encode(entryPoint.getUserOpHash(op), uint48(0), address(env.implementation())))
        );
        // Tests assert the precise input crossing the precompile boundary.
        // Cryptographic verification itself is exercised by the Go SDK and devnet smoke test.
        vm.mockCall(PQ, abi.encodePacked(pk, sig, message), abi.encode(uint256(1)));
    }

    function testHandleOpsBothModesAndReplay() public {
        for (uint256 mode; mode < 2; ++mode) {
            PackedUserOperation[] memory ops = new PackedUserOperation[](1);
            ops[0] = operation(mode == 1, mode);
            entryPoint.handleOps(ops, payable(address(this)));
            assertEq(env.target().balanceOf(ops[0].sender), 1);
            assertEq(entryPoint.getNonce(ops[0].sender, 0), 1);
            vm.expectRevert();
            entryPoint.handleOps(ops, payable(address(this)));
        }
    }

    function testTamperedSignatureRejectedInBothModes() public {
        for (uint256 mode; mode < 2; ++mode) {
            PackedUserOperation[] memory ops = new PackedUserOperation[](1);
            ops[0] = operation(mode == 1, mode);
            // Replace the precompile mock with an explicit verification failure.
            vm.clearMockedCalls();
            vm.mockCall(PQ, bytes(""), abi.encode(uint256(0)));
            vm.expectRevert();
            entryPoint.handleOps(ops, payable(address(this)));
            assertEq(env.target().balanceOf(ops[0].sender), 0);
        }
    }

    function testStorageRegistrationIsImmutableAndExactLength() public {
        MLDSAStorageValidator validator = env.storageValidator();
        bytes memory pk = key();
        bytes32 hash = validator.register(pk);
        assertEq(validator.publicKey(hash), pk);
        validator.register(pk);
        assertEq(validator.publicKey(hash), pk);
        vm.expectRevert(MLDSAStorageValidator.InvalidPublicKeyLength.selector);
        validator.register(new bytes(1951));
        assertFalse(validator.validateSignature(bytes32(0), bytes32(0), new bytes(3309)));
    }

    function testCalldataSizeDifference() public {
        PackedUserOperation[] memory a = new PackedUserOperation[](1);
        PackedUserOperation[] memory b = new PackedUserOperation[](1);
        a[0] = operation(false, 0);
        b[0] = operation(true, 0);
        assertEq(
            abi.encodeCall(entryPoint.handleOps, (a, payable(address(this)))).length
                - abi.encodeCall(entryPoint.handleOps, (b, payable(address(this)))).length,
            1952
        );
    }
}
