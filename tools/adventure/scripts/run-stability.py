#!/usr/bin/env python3
"""Supervise an indefinite adventure soak and collect bounded host/node evidence."""
import argparse
from datetime import datetime, timezone
import json
import logging
from logging.handlers import RotatingFileHandler
from pathlib import Path
import shutil
import signal
import subprocess
import threading
import time
import urllib.request


def heads(url):
    tags = ['latest', 'safe', 'finalized']
    request = urllib.request.Request(url, data=json.dumps([
        dict(jsonrpc='2.0', id=i, method='eth_getBlockByNumber', params=[tag, False])
        for i, tag in enumerate(tags)
    ]).encode(), headers={'Content-Type': 'application/json'})
    with urllib.request.urlopen(request, timeout=5) as response:
        replies = json.load(response)
    result = {}
    for reply in replies:
        block = reply.get('result')
        result[tags[reply['id']]] = ({key: block.get(key) for key in ('number', 'hash', 'parentHash', 'timestamp', 'gasUsed', 'gasLimit')}
                                            if block else {'error': reply.get('error', 'no block')})
    return result


def command(*args):
    try:
        p = subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.PIPE, universal_newlines=True, timeout=10)
        return dict(exitCode=p.returncode, stdout=p.stdout, stderr=p.stderr)
    except (OSError, subprocess.TimeoutExpired) as error:
        return {'error': str(error)}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('-f', '--config', required=True)
    parser.add_argument('--output', required=True)
    parser.add_argument('--binary', default='./adventure')
    parser.add_argument('--replica-rpc', default='http://127.0.0.1:8223')
    parser.add_argument('--interval', type=float, default=15)
    parser.add_argument('--min-free-gib', type=float, default=10)
    args = parser.parse_args()
    if args.interval < 1 or args.min_free_gib <= 0:
        parser.error('interval and min-free-gib must be positive')
    config = json.loads(Path(args.config).read_text())
    out = Path(args.output).resolve()
    out.mkdir(parents=True, exist_ok=True, mode=0o700)
    # One wrapper per output directory. The child separately locks its signing-key file.
    import fcntl
    with (out / 'supervisor.lock').open('w') as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            parser.error('another stability supervisor is using this output directory')
        logger = logging.getLogger('stability')
        logger.setLevel(logging.INFO)
        handler = RotatingFileHandler(out / 'monitor.jsonl', maxBytes=32 << 20, backupCount=8)
        logger.addHandler(handler)

        def emit(event, **data):
            logger.info(json.dumps(dict(time=datetime.now(timezone.utc).isoformat(), event=event, **data)))

        emit('supervisor_start', cliHelp=command(str(Path(args.binary).resolve()), 'stability-bench', '--help'),
             commits=command('git', 'rev-parse', 'HEAD'),
             images=command('docker', 'inspect', '--format', '{{.Name}} image={{.Image}} restarts={{.RestartCount}}', 'op-reth-seq', 'op-reth-rpc'),
             flashblockOffset=command('docker', 'exec', 'op-reth-seq', 'printenv', 'FLASHBLOCK_SEND_OFFSET_MS'))
        child = subprocess.Popen([str(Path(args.binary).resolve()), 'stability-bench', '-f', str(Path(args.config).resolve()), '--output', str(out)],
                                 stdout=subprocess.PIPE, stderr=subprocess.STDOUT, universal_newlines=True)
        stopping = threading.Event()

        def stop(_signal=None, _frame=None):
            if not stopping.is_set():
                stopping.set()
                emit('stop_requested')
                if child.poll() is None:
                    child.send_signal(signal.SIGTERM)

        signal.signal(signal.SIGTERM, stop)
        signal.signal(signal.SIGINT, stop)

        def capture():
            for line in child.stdout:
                emit('generator', message=line.rstrip())

        reader = threading.Thread(target=capture, daemon=True)
        reader.start()
        guard_failed = False
        next_sample = time.monotonic()
        try:
            while child.poll() is None:
                if time.monotonic() >= next_sample:
                    next_sample = time.monotonic() + args.interval
                    usage = shutil.disk_usage(out)
                    sample = dict(diskTotal=usage.total, diskUsed=usage.used, diskFree=usage.free,
                                  docker=command('docker', 'stats', '--no-stream', '--format', '{{json .}}', 'op-reth-seq', 'op-reth-rpc', 'op-batcher'),
                                  state=command('docker', 'inspect', '--format', '{{.Name}} status={{.State.Status}} restarts={{.RestartCount}}', 'op-reth-seq', 'op-reth-rpc', 'op-batcher'))
                    for name, url in [('sequencer', config['rpc'][0]), ('replica', args.replica_rpc)]:
                        try:
                            sample[name] = heads(url)
                        except Exception as error:
                            # Keep the outage visible; the generator pauses on stale RPC observations.
                            sample[name] = {'error': str(error)}
                    emit('resources', **sample)
                    if usage.free < args.min_free_gib * (1 << 30):
                        guard_failed = True
                        emit('disk_low', free=usage.free, thresholdGiB=args.min_free_gib)
                        stop()
                time.sleep(.2)
        except BaseException:
            stop()
            raise
        finally:
            stop()
            child.wait()  # The generator owns its bounded drain deadline.
            reader.join(timeout=2)
            emit('supervisor_stop', exitCode=child.returncode)
            handler.close()
        return child.returncode or (2 if guard_failed else 0)


if __name__ == '__main__':
    raise SystemExit(main())
