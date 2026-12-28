// SPDX-License-Identifier: MIT
pragma solidity ^0.8.29;

import {SmartWalletEntry} from "wallet/SmartWalletEntry.sol";
import {SmartWalletFactory} from "wallet/SmartWalletFactory.sol";
import {InitialOwner} from "wallet/Types.sol";
import {IEntryPoint} from "account-abstraction/interfaces/IEntryPoint.sol";
import {MLDSACalldataValidator, MLDSAStorageValidator} from "./MLDSAValidators.sol";

/// @notice A state-changing mint-shaped call, identical in both benchmark arms.
contract BenchMint {
    mapping(address => uint256) public balanceOf;
    event Minted(address indexed wallet, uint256 amount);

    function mint(uint256 amount) external {
        balanceOf[msg.sender] += amount;
        emit Minted(msg.sender, amount);
    }
}

/// @notice Devnet-only deployment helper. Setup gas is excluded from measured load.
contract BenchEnvironment {
    IEntryPoint public constant ENTRY_POINT = IEntryPoint(0x0000000071727De22E5E9d8BAf0edAc6f37da032);
    SmartWalletEntry public immutable implementation;
    SmartWalletFactory public immutable factory;
    BenchMint public immutable target;
    MLDSACalldataValidator public immutable calldataValidator;
    MLDSAStorageValidator public immutable storageValidator;
    address public immutable setupOwner;
    event AccountReady(uint256 indexed index, address indexed wallet, bytes32 keyHash, bool stored);

    constructor() {
        require(block.chainid == 195 || block.chainid == 31337, "devnet only");
        require(address(ENTRY_POINT).code.length != 0, "EntryPoint v0.7 required");
        setupOwner = msg.sender;
        implementation = new SmartWalletEntry();
        factory = new SmartWalletFactory(address(implementation));
        target = new BenchMint();
        calldataValidator = new MLDSACalldataValidator();
        storageValidator = new MLDSAStorageValidator();
    }

    function account(bytes32 keyHash, uint256 index, bool stored) public view returns (address) {
        InitialOwner[] memory owners = new InitialOwner[](1);
        owners[0] = InitialOwner(keyHash, stored ? address(storageValidator) : address(calldataValidator));
        return factory.getAddress(owners, index);
    }

    function createAccounts(uint256 start, bytes[] calldata keys, bool stored, uint256 depositPerWallet)
        external
        payable
    {
        require(msg.sender == setupOwner, "setup owner only");
        require(msg.value == keys.length * depositPerWallet, "deposit mismatch");
        for (uint256 i; i < keys.length; ++i) {
            require(keys[i].length == 1952, "invalid public key");
            bytes32 keyHash = keccak256(keys[i]);
            if (stored) storageValidator.register(keys[i]);
            InitialOwner[] memory owners = new InitialOwner[](1);
            owners[0] = InitialOwner(keyHash, stored ? address(storageValidator) : address(calldataValidator));
            address wallet = factory.createAccount(owners, start + i);
            ENTRY_POINT.depositTo{value: depositPerWallet}(wallet);
            emit AccountReady(start + i, wallet, keyHash, stored);
        }
    }
}
