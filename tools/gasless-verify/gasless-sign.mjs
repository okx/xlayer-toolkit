#!/usr/bin/env node
/**
 * gasless-sign.mjs — Sign-only gasless transaction tool (TD §4.7)
 * Usage: node gasless-sign.mjs [approve|transfer|spend] [--raw]
 */

import { existsSync } from 'fs';
import { execSync } from 'child_process';
import { resolve, dirname } from 'path';
import { fileURLToPath } from 'url';

const __dirname = dirname(fileURLToPath(import.meta.url));

// Auto-install ethers if missing
if (!existsSync(resolve(__dirname, 'node_modules/ethers'))) {
  console.log('Installing ethers...');
  execSync('npm install --prefix . ethers', { cwd: __dirname, stdio: 'inherit' });
}

const { ethers } = await import(resolve(__dirname, 'node_modules/ethers/lib/esm/ethers.js'));

// Protocol constants
const GASLESS_PROXY_ADDR = '0x70CA900387FCD29C2A71d511F10E5c961dc9363F';
const DEFAULT_SPENDER = '0x203B9aD06aeb929427E233587F0020661dd23B11';
const DEAD_ADDR = '0x000000000000000000000000000000000000dEaD';

// ERC20 selectors
const APPROVE_SELECTOR = '0x095ea7b3';
const TRANSFER_SELECTOR = '0xa9059cbb';
const TRANSFER_FROM_SELECTOR = '0x23b872dd';

// Parse arguments
const args = process.argv.slice(2);
const RAW_MODE = args.includes('--raw');
const SCENARIO = args.find(a => !a.startsWith('--')) || process.env.SCENARIO || 'transfer';

// Environment configuration
const RPC_URL = process.env.RPC_URL || '';
const PRIVATE_KEY = process.env.PRIVATE_KEY || '';
const TX_TYPE = process.env.TX_TYPE || 'legacy';
const GAS_LIMIT = BigInt(process.env.GAS_LIMIT || '200000');
const AMOUNT = BigInt(process.env.AMOUNT || '0');
const CHAIN_ID = process.env.CHAIN_ID || '';
const NONCE = process.env.NONCE || '';
const RECIPIENT = process.env.RECIPIENT || DEAD_ADDR;
const SPEND_TARGET = process.env.SPEND_TARGET || DEFAULT_SPENDER;

// Determine if we can work offline
const hasChainIdAndNonce = CHAIN_ID !== '' && NONCE !== '';

if (!hasChainIdAndNonce && !RPC_URL) {
  console.error('Error: either RPC_URL or both CHAIN_ID and NONCE must be provided');
  process.exit(1);
}

// Create wallet
let wallet;
let provider = null;

if (RPC_URL) {
  provider = new ethers.JsonRpcProvider(RPC_URL);
}

if (PRIVATE_KEY) {
  wallet = provider ? new ethers.Wallet(PRIVATE_KEY, provider) : new ethers.Wallet(PRIVATE_KEY);
} else {
  wallet = ethers.Wallet.createRandom();
  if (provider) wallet = wallet.connect(provider);
  if (!RAW_MODE) console.log(`Generated temporary wallet: ${wallet.address}`);
}

// Get chain ID and nonce (offline or from RPC)
let chainId, nonce;
if (hasChainIdAndNonce) {
  chainId = BigInt(CHAIN_ID);
  nonce = parseInt(NONCE);
} else {
  chainId = BigInt(await provider.send('eth_chainId', []));
  nonce = await provider.getTransactionCount(wallet.address, 'pending');
}

// Build calldata
const abiCoder = ethers.AbiCoder.defaultAbiCoder();
let calldata;
let toAddress = RECIPIENT;

switch (SCENARIO) {
  case 'approve':
    calldata = APPROVE_SELECTOR + abiCoder.encode(['address', 'uint256'], [DEFAULT_SPENDER, AMOUNT]).slice(2);
    break;
  case 'transfer':
    calldata = TRANSFER_SELECTOR + abiCoder.encode(['address', 'uint256'], [DEAD_ADDR, AMOUNT]).slice(2);
    break;
  case 'spend':
    calldata = TRANSFER_FROM_SELECTOR + abiCoder.encode(['address', 'address', 'uint256'], [wallet.address, SPEND_TARGET, AMOUNT]).slice(2);
    break;
  default:
    console.error(`Unknown scenario: ${SCENARIO}`);
    process.exit(1);
}

// Construct transaction — ALWAYS gasPrice=0 for gasless signing
let tx;
if (TX_TYPE === '1559') {
  tx = {
    type: 2,
    to: toAddress,
    data: calldata,
    nonce: nonce,
    chainId: chainId,
    gasLimit: GAS_LIMIT,
    maxFeePerGas: 0n,
    maxPriorityFeePerGas: 0n,
    value: 0n,
  };
} else {
  tx = {
    type: 0,
    to: toAddress,
    data: calldata,
    nonce: nonce,
    chainId: chainId,
    gasLimit: GAS_LIMIT,
    gasPrice: 0n,
    value: 0n,
  };
}

if (!RAW_MODE) {
  console.log('=== Configuration ===');
  console.log(`TX Type: ${TX_TYPE}`);
  console.log(`Scenario: ${SCENARIO}`);
  console.log(`Account: ${wallet.address}`);
  console.log(`Chain ID: ${chainId}`);
  console.log(`Nonce: ${nonce}`);
  console.log(`Gas Price: 0 (gasless)`);
}

// Sign transaction
const signedTx = await wallet.signTransaction(tx);

if (RAW_MODE) {
  // Output ONLY the hex — no other text
  process.stdout.write(signedTx);
} else {
  console.log(`\n=== Signed Raw Transaction ===`);
  console.log(signedTx);
}
