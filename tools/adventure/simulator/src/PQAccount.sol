// SPDX-License-Identifier: UNLICENSED
pragma solidity ^0.8.13;

/// @notice Minimal account-abstraction-style verifier used by `adventure precompile-bench`.
/// A caller submits a public key and post-quantum signature over `digest` in calldata. The contract
/// checks the registered key hash and verifies through the XLayer PQ precompile. Only one key-hash
/// storage slot is read, instead of loading the full public key from storage.
/// A valid signature bumps a per-key counter, so the bench can confirm on-chain how many
/// verifications succeeded. There is deliberately no replay protection: the bench reuses one signed
/// digest per key, and every call must still pay for a full verification.
contract PQAccount {
    /// @dev ML-DSA-65 input: `pk (1952) ++ sig (3309) ++ msg`. Gas: 9000 + 6 per message word.
    address internal constant ML_DSA = address(0x786C617965720000000000000000000000000100);
    /// @dev SLH-DSA-SHA2-128s input: `pk (32) ++ msg (32) ++ sig (7856)`. Gas: 30000 flat.
    address internal constant SLH_DSA = address(0x786C617965720000000000000000000000000101);

    error InvalidSignature();
    error InvalidPublicKey();

    event Executed(uint256 indexed id);

    /// @notice Commitment to the registered PQ public key per account id.
    mapping(uint256 => bytes32) public pubkeyHashes;
    /// @notice Number of signatures verified successfully per account id.
    mapping(uint256 => uint256) public executed;

    function register(uint256 id, bytes calldata pk) external {
        pubkeyHashes[id] = keccak256(pk);
    }

    function executeMlDsa(uint256 id, bytes32 digest, bytes calldata pk, bytes calldata sig) external {
        _checkKey(id, pk, 1952);
        _verify(ML_DSA, abi.encodePacked(pk, sig, digest));
        _done(id);
    }

    function executeSlhDsa(uint256 id, bytes32 digest, bytes calldata pk, bytes calldata sig) external {
        _checkKey(id, pk, 32);
        _verify(SLH_DSA, abi.encodePacked(pk, digest, sig));
        _done(id);
    }

    function _checkKey(uint256 id, bytes calldata pk, uint256 expectedLength) private view {
        if (pk.length != expectedLength || keccak256(pk) != pubkeyHashes[id]) revert InvalidPublicKey();
    }

    function _verify(address precompile, bytes memory input) private view {
        (bool ok, bytes memory out) = precompile.staticcall(input);
        if (!ok || out.length != 32 || abi.decode(out, (uint256)) != 1) revert InvalidSignature();
    }

    function _done(uint256 id) private {
        unchecked {
            executed[id]++;
        }
        emit Executed(id);
    }
}
