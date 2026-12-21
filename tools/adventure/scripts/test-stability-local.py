#!/usr/bin/env python3
"""Exercise real ERC20/v4 contracts plus an exact-input PQ precompile double on local Anvil."""
import argparse
from stability_paths import BINARY, binary_path, local_directory, local_port
import json
import os
import re
import signal
import socket
import subprocess
import time
import urllib.request

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('--binary', type=binary_path, required=True)
parser.add_argument('--output', type=local_directory, required=True)
parser.add_argument('--port', type=local_port, default=18596)
args = parser.parse_args()
binary = str(BINARY)
work = args.output
work.mkdir(mode=0o700, parents=True, exist_ok=True)
if any(path.is_symlink() for path in work.rglob('*')):
    parser.error('local test directory must not contain symlinks')
url = f'http://127.0.0.1:{args.port}'

def rpc(method, params):
    request = urllib.request.Request(url, data=json.dumps(dict(jsonrpc='2.0', id=1, method=method, params=params)).encode(), headers={'Content-Type': 'application/json'})
    with urllib.request.urlopen(request, timeout=10) as response:
        result = json.load(response)
    if 'error' in result:
        raise RuntimeError(result['error'])
    return result['result']

def run(*command):
    p = subprocess.run([binary, *command], cwd=work, stdout=subprocess.PIPE, stderr=subprocess.PIPE, universal_newlines=True, timeout=120)
    if p.returncode:
        raise RuntimeError(p.stdout + p.stderr)
    return p.stdout + p.stderr

# Never inject test code into an unrelated node already listening on the chosen port.
with socket.socket() as probe:
    probe.bind(('127.0.0.1', args.port))
    # Use the kernel-confirmed numeric port, never the original CLI token.
    port = probe.getsockname()[1]

with (work / 'anvil.log').open('w') as node_log:
    node = subprocess.Popen(['anvil', f'--port={port:d}', '--chain-id', '195', '--hardfork', 'prague', '--gas-limit', '210000000', '--block-time', '0.2', '--silent'], stdout=node_log, stderr=node_log)
    try:
        for _ in range(100):
            if node.poll() is not None:
                raise RuntimeError('Anvil exited before startup')
            try:
                rpc('eth_chainId', [])
                break
            except Exception:
                time.sleep(.1)
        else:
            raise RuntimeError('Anvil did not start')
        config = dict(rpc=[url], accounts=10, concurrency=1, accountOffset='', targetTPS=0, maxBatchSize=10, mempoolPauseThreshold=100, gasPriceGwei=1, saveTxHashes=False,
                      senderPrivateKey='ac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80',
                      precompileParams={'scheme': 'ml-dsa', 'keys': 1, 'invalidRatio': 0})
        (work / 'config.json').write_text(json.dumps(config))
        run('pq-vectors', '--scheme', 'ml-dsa', '--count', '1', '--out', 'vectors.json')
        vector = json.loads((work / 'vectors.json').read_text())['vectors'][0]
        raw = vector['pk'] + vector['sig'][2:] + vector['digest'][2:]
        expected = subprocess.check_output(['cast', 'keccak', raw], universal_newlines=True).strip()[2:]
        code = '0x365f5f37365f207f' + expected + '145f5260205ff3'
        rpc('anvil_setCode', ['0x786c617965720000000000000000000000000100', code])
        erc = run('erc20-init', '1ETH', '-f', 'config.json')
        erc_address = re.search(r'ERC20 Address: (0x[0-9a-fA-F]{40})', erc).group(1)
        uni = run('uni-init', '1ETH', '-f', 'config.json')
        deployment = dict(re.findall(r'(PoolManager|SwapRouter|ERC20)=(0x[0-9a-fA-F]{40})', uni))
        run('precompile-init', '1ETH', '--scheme', 'ml-dsa', '--keys', '1', '-f', 'config.json')
        config['stability'] = dict(erc20=erc_address, router=deployment['SwapRouter'], token=deployment['ERC20'], manager=deployment['PoolManager'],
                                   initialTPS=20, maxTPS=100, windowBlocks=5, minBalance='0.01ETH', refillBalance='0.1ETH', drainTimeoutSeconds=20)
        (work / 'config.json').write_text(json.dumps(config))
        pk = (work / 'testdata/accounts/accounts-10.txt').read_text().splitlines()[0]
        sender = subprocess.check_output(['cast', 'wallet', 'address', '--private-key', pk], universal_newlines=True).strip()
        rpc('anvil_setBalance', [sender, hex(3 * 10**15)])
        for session in range(2):
            with (work / f'bench-{session}.log').open('w') as log:
                p = subprocess.Popen([binary, 'stability-bench', '-f', 'config.json', '--output', 'results'], cwd=work, stdout=log, stderr=log)
                try:
                    time.sleep(16)
                    assert p.poll() is None, (work / f'bench-{session}.log').read_text()
                    p.send_signal(signal.SIGTERM)
                    assert p.wait(timeout=30) == 0, (work / f'bench-{session}.log').read_text()
                finally:
                    if p.poll() is None:
                        p.kill()
                        p.wait()
        events = [json.loads(line) for path in sorted((work / 'results').glob('metrics-*.jsonl')) for line in path.read_text().splitlines()]
        stops = [e for e in events if e['event'] == 'stop']
        assert len(stops) == 2 and all(e['remaining'] == 0 for e in stops), stops
        for end in stops:
            assert all(end['counts'][i]['successful'] > 0 and end['counts'][i]['failed'] == 0 for i in range(3)), end
        assert stops[0]['counts'][3]['successful'] > 0, stops
        assert all(e['pending'] <= 10 for e in events if e['event'] == 'block')
        result = dict(sessions=2, counters=[e['counts'] for e in stops], pendingAfterStop=0,
                      validation='real ERC20 Transfer and v4 Swap; PQAccount Executed with exact-input precompile double; not real ML-DSA execution performance')
        (work / 'validation.json').write_text(json.dumps(result, indent=2))
        print(json.dumps(result, indent=2))
    finally:
        node.terminate()
        node.wait(timeout=10)
