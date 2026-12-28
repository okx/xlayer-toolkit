// SPDX-License-Identifier: MIT
pragma solidity ^0.8.29;

import {IValidator} from "wallet/interfaces/IValidator.sol";

abstract contract MLDSAVerifier is IValidator {
    address internal constant PRECOMPILE = 0x786C617965720000000000000000000000000100;
    uint256 internal constant PUBLIC_KEY_BYTES = 1952;
    uint256 internal constant SIGNATURE_BYTES = 3309;

    function _verify(bytes memory input) internal view returns (bool) {
        (bool ok, bytes memory result) = PRECOMPILE.staticcall(input);
        return ok && result.length == 32 && abi.decode(result, (uint256)) == 1;
    }
}

/// @notice The wallet stores the key hash. Every UserOperation supplies pk || sig.
contract MLDSACalldataValidator is MLDSAVerifier {
    function validateSignature(bytes32 keyHash, bytes32 messageHash, bytes calldata data) external view returns (bool) {
        if (data.length != PUBLIC_KEY_BYTES + SIGNATURE_BYTES) return false;
        bytes calldata pk = data[:PUBLIC_KEY_BYTES];
        if (keccak256(pk) != keyHash) return false;
        return _verify(abi.encodePacked(pk, data[PUBLIC_KEY_BYTES:], messageHash));
    }
}

/// @notice An immutable, content-addressed registry stores full keys outside wallet storage.
/// Anyone may register a key, but cannot replace a registered key with different bytes.
contract MLDSAStorageValidator is MLDSAVerifier {
    mapping(bytes32 => bytes) private publicKeys;
    error InvalidPublicKeyLength();

    function register(bytes calldata pk) external returns (bytes32 keyHash) {
        if (pk.length != PUBLIC_KEY_BYTES) revert InvalidPublicKeyLength();
        keyHash = keccak256(pk);
        if (publicKeys[keyHash].length == 0) publicKeys[keyHash] = pk;
    }

    function publicKey(bytes32 keyHash) external view returns (bytes memory) {
        return publicKeys[keyHash];
    }

    function validateSignature(bytes32 keyHash, bytes32 messageHash, bytes calldata data) external view returns (bool) {
        if (data.length != SIGNATURE_BYTES) return false;
        bytes memory pk = publicKeys[keyHash];
        if (pk.length != PUBLIC_KEY_BYTES) return false;
        return _verify(abi.encodePacked(pk, data, messageHash));
    }
}
