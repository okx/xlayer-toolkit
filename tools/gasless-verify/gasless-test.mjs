#!/usr/bin/env node
/**
 * gasless-test.mjs — Single-TX gasless submit & observe tool (TD §4.6)
 * Usage: node gasless-test.mjs [approve|transfer|spend]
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

// Environment configuration
const RPC_URL = process.env.RPC_URL;
const CA_CERT = process.env.CA_CERT || '';
const PRIVATE_KEY = process.env.PRIVATE_KEY || '';
const TX_TYPE = process.env.TX_TYPE || 'legacy';
const SCENARIO = process.argv[2] || process.env.SCENARIO || 'transfer';
const GAS_LIMIT = BigInt(process.env.GAS_LIMIT || '200000');
const AMOUNT = BigInt(process.env.AMOUNT || '0');
const CHAIN_ID = process.env.CHAIN_ID || '';
const NONCE = process.env.NONCE || '';
const RECIPIENT = process.env.RECIPIENT || DEAD_ADDR;
const SPEND_TARGET = process.env.SPEND_TARGET || DEFAULT_SPENDER;

if (!RPC_URL) {
  console.error('Error: RPC_URL environment variable is required');
  process.exit(1);
}

// Create provider and wallet
const provider = new ethers.JsonRpcProvider(RPC_URL);
let wallet;
if (PRIVATE_KEY) {
  wallet = new ethers.Wallet(PRIVATE_KEY, provider);
} else {
  wallet = ethers.Wallet.createRandom().connect(provider);
  console.log(`Generated temporary wallet: ${wallet.address}`);
}

// Get chain ID and nonce
const chainId = CHAIN_ID ? BigInt(CHAIN_ID) : BigInt(await provider.send('eth_chainId', []));
const nonce = NONCE ? parseInt(NONCE) : await provider.getTransactionCount(wallet.address, 'pending');

console.log('=== Configuration ===');
console.log(`RPC: ${RPC_URL}`);
console.log(`TX Type: ${TX_TYPE}`);
console.log(`Scenario: ${SCENARIO}`);
console.log(`Account: ${wallet.address}`);
console.log(`Chain ID: ${chainId}`);
console.log(`Nonce: ${nonce}`);

// Build calldata based on scenario
const abiCoder = ethers.AbiCoder.defaultAbiCoder();
let calldata;
let toAddress = GASLESS_PROXY_ADDR; // default, overridden per scenario

switch (SCENARIO) {
  case 'approve':
    calldata = APPROVE_SELECTOR + abiCoder.encode(['address', 'uint256'], [DEFAULT_SPENDER, AMOUNT]).slice(2);
    toAddress = RECIPIENT;
    break;
  case 'transfer':
    calldata = TRANSFER_SELECTOR + abiCoder.encode(['address', 'uint256'], [DEAD_ADDR, AMOUNT]).slice(2);
    toAddress = RECIPIENT;
    break;
  case 'spend':
    calldata = TRANSFER_FROM_SELECTOR + abiCoder.encode(['address', 'address', 'uint256'], [wallet.address, SPEND_TARGET, AMOUNT]).slice(2);
    toAddress = RECIPIENT;
    break;
  default:
    console.error(`Unknown scenario: ${SCENARIO}`);
    process.exit(1);
}

console.log(`Calldata: ${calldata.slice(0, 10)}...`);

// Pre-check: getGaslessAllowance
try {
  const selector = calldata.slice(0, 10);
  const allowanceData = '0x' + ethers.id('getGaslessAllowance(address,bytes4)').slice(2, 10) +
    abiCoder.encode(['address', 'bytes4'], [toAddress, selector]).slice(2);
  const result = await provider.send('eth_call', [{ to: GASLESS_PROXY_ADDR, data: allowanceData }, 'latest']);
  const decoded = abiCoder.decode(['bool', 'uint256'], result);
  console.log(`\n=== Pre-check: getGaslessAllowance ===`);
  console.log(`allowed=${decoded[0]}, gasLimit=${decoded[1]}`);
} catch (e) {
  console.log(`\nPre-check failed (may be expected): ${e.message}`);
}

// Construct transaction — ALWAYS use gasPrice=0 for gasless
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
  // Legacy type-0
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

// Sign transaction
const signedTx = await wallet.signTransaction(tx);
console.log(`\n=== Signed Transaction ===`);
console.log(`Raw TX: ${signedTx.slice(0, 40)}...`);

// Submit transaction
console.log(`\n=== Submitting Transaction ===`);
try {
  const txHash = await provider.send('eth_sendRawTransaction', [signedTx]);
  console.log(`TX Hash: ${txHash}`);

  // Poll for receipt
  console.log(`\nPolling for receipt (10 attempts, 2s interval)...`);
  for (let i = 0; i < 10; i++) {
    await new Promise(r => setTimeout(r, 2000));
    const receipt = await provider.send('eth_getTransactionReceipt', [txHash]);
    if (receipt) {
      console.log(`\n=== Receipt ===`);
      console.log(`status: ${receipt.status}`);
      console.log(`effectiveGasPrice: ${receipt.effectiveGasPrice}`);
      console.log(`gasUsed: ${receipt.gasUsed}`);
      console.log(`blockNumber: ${receipt.blockNumber}`);
      process.exit(0);
    }
  }
  console.log('Timeout waiting for receipt after 20s');
  process.exit(1);
} catch (e) {
  console.log(`\nTransaction rejected: ${e.message}`);
  if (SCENARIO === 'spend') {
    console.log('(rejection is expected for spend scenario)');
  }
  process.exit(SCENARIO === 'spend' ? 0 : 1);
}
