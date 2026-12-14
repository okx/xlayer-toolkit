// SPDX-License-Identifier: UNLICENSED
pragma solidity ^0.8.13;

/// @notice Minimal account-abstraction-style verifier used by `adventure precompile-bench`.
/// A caller submits a post-quantum signature over `digest`; the contract looks up the registered
/// public key and verifies it through the XLayer ML-DSA-65 or SLH-DSA-SHA2-128s precompile.
/// A valid signature bumps a per-key counter, so the bench can confirm on-chain how many
/// verifications succeeded. There is deliberately no replay protection: the bench reuses one signed
/// digest per key, and every call must still pay for a full verification.
contract PQAccount {
    /// @dev ML-DSA-65 input: `pk (1952) ++ sig (3309) ++ msg`. Gas: 9000 + 6 per message word.
    address internal constant ML_DSA = address(0x786C617965720000000000000000000000000100);
    /// @dev SLH-DSA-SHA2-128s input: `pk (32) ++ msg (32) ++ sig (7856)`. Gas: 30000 flat.
    address internal constant SLH_DSA = address(0x786C617965720000000000000000000000000101);

    error InvalidSignature();

    event Executed(uint256 indexed id);

    /// @notice Registered PQ public key per account id.
    mapping(uint256 => bytes) public pubkeys;
    /// @notice Number of signatures verified successfully per account id.
    mapping(uint256 => uint256) public executed;

    function register(uint256 id, bytes calldata pk) external {
        pubkeys[id] = pk;
    }

    function executeMlDsa(uint256 id, bytes32 digest, bytes calldata sig) external {
        _verify(ML_DSA, abi.encodePacked(pubkeys[id], sig, digest));
        _done(id);
    }

    function executeSlhDsa(uint256 id, bytes32 digest, bytes calldata sig) external {
        _verify(SLH_DSA, abi.encodePacked(pubkeys[id], digest, sig));
        _done(id);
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
