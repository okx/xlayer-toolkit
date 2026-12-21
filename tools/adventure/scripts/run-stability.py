#!/usr/bin/env python3
"""Supervise an indefinite adventure soak and collect bounded host/node evidence."""
import argparse
from datetime import datetime, timezone
import json
import logging
import math
from logging.handlers import RotatingFileHandler
from stability_paths import BINARY, binary_path, config_path, run_directory
import shutil
import signal
import subprocess
import threading
import time
import urllib.request

GIB = 1 << 30
SEQUENCER = 'http://127.0.0.1:8123'
REPLICA = 'http://127.0.0.1:8223'
METRICS = 'http://127.0.0.1:17300/metrics'
PPROF = 'http://127.0.0.1:16060'


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


LOCAL_HTTP = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())


def heads(replica):
    url = REPLICA if replica else SEQUENCER
    tags = ['latest', 'safe', 'finalized']
    request = urllib.request.Request(url, data=json.dumps([
        dict(jsonrpc='2.0', id=i, method='eth_getBlockByNumber', params=[tag, False])
        for i, tag in enumerate(tags)
    ]).encode(), headers={'Content-Type': 'application/json'})
    with LOCAL_HTTP.open(request, timeout=5) as response:
        replies = json.load(response)
    result = {}
    for reply in replies:
        block = reply.get('result')
        result[tags[reply['id']]] = ({key: block.get(key) for key in ('number', 'hash', 'parentHash', 'timestamp', 'gasUsed', 'gasLimit')}
                                            if block else {'error': reply.get('error', 'no block')})
    return result


def command(*args, timeout=10):
    try:
        p = subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.PIPE, universal_newlines=True, timeout=timeout)
        return dict(exitCode=p.returncode, stdout=p.stdout, stderr=p.stderr)
    except (OSError, subprocess.TimeoutExpired) as error:
        return {'error': str(error)}


def batcher_metrics():
    values = {}
    with LOCAL_HTTP.open(METRICS, timeout=5) as response:
        for raw in response:
            line = raw.decode('utf-8').strip()
            if not line or line.startswith('#'):
                continue
            if not line.startswith(('go_memstats_', 'go_gc_', 'process_resident_memory_bytes', 'op_batcher_')):
                continue
            fields = line.rsplit(None, 1)
            if len(fields) != 2:
                continue
            try:
                value = float(fields[1])
            except ValueError:
                continue
            if math.isfinite(value):
                values[fields[0]] = value
    if values.get('process_resident_memory_bytes', 0) <= 0:
        raise ValueError('batcher metrics missing a positive process_resident_memory_bytes')
    return values


def save_heap(out):
    # No forced GC: preserve normal GC behavior during periodic observations.
    path = out / ('batcher-heap-' + datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%S.%fZ') + '.pb.gz')
    temporary = path.with_suffix(path.suffix + '.partial')
    try:
        with LOCAL_HTTP.open(PPROF + '/debug/pprof/heap', timeout=30) as response:
            with temporary.open('xb') as stream:
                size = 0
                while True:
                    data = response.read(1 << 20)
                    if not data:
                        break
                    size += len(data)
                    if size > 128 << 20:
                        raise ValueError('heap profile exceeds 128 MiB capture limit')
                    stream.write(data)
        if size < 2:
            raise ValueError('empty heap profile')
        with temporary.open('rb') as stream:
            if stream.read(2) != b'\x1f\x8b':
                raise ValueError('pprof response is not a gzip profile')
        temporary.replace(path)
        profiles = sorted(out.glob('batcher-heap-*.pb.gz'))
        # Preserve the baseline plus the most recent captures.
        for old in profiles[1:-11]:
            old.unlink()
        return dict(path=str(path), bytes=size)
    finally:
        if temporary.exists():
            temporary.unlink()


def start_generator(config, output):
    # Recheck the paths at launch. Each value belongs to one named Cobra flag.
    config = config_path(config)
    output = run_directory(output)
    return subprocess.Popen(
        [str(BINARY), 'stability-bench', f'--config-file={config}', f'--output={output}'],
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT, universal_newlines=True,
        shell=False,
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('-f', '--config', type=config_path, required=True)
    parser.add_argument('--output', type=run_directory, required=True)
    parser.add_argument('--binary', type=binary_path, default='./adventure')
    parser.add_argument('--replica-rpc', choices=[REPLICA], default=REPLICA)
    parser.add_argument('--interval', type=float, default=15)
    parser.add_argument('--min-free-gib', type=float, default=10)
    parser.add_argument('--batcher-metrics-url', choices=[METRICS], help='Optional batcher /metrics URL; enables Go memory collection')
    parser.add_argument('--batcher-pprof-url', choices=[PPROF], help='Optional pprof base URL, e.g. http://127.0.0.1:16060')
    parser.add_argument('--batcher-max-rss-gib', type=float, default=0,
                        help='At this RSS, stop load, capture heap, then stop op-batcher; 0 disables')
    parser.add_argument('--heap-interval', type=float, default=300)
    parser.add_argument('--heap-growth-gib', type=float, default=1)
    parser.add_argument('--require-devnet-running', action='store_true',
                        help='Stop load if a monitored devnet component exits')
    args = parser.parse_args()
    if args.interval < 1 or args.min_free_gib <= 0:
        parser.error('interval and min-free-gib must be positive')
    if args.batcher_max_rss_gib < 0 or args.heap_interval < 30 or args.heap_growth_gib <= 0:
        parser.error('invalid batcher capture settings')
    if (args.batcher_pprof_url or args.batcher_max_rss_gib) and not args.batcher_metrics_url:
        parser.error('batcher pprof and RSS protection require --batcher-metrics-url')
    if not all(math.isfinite(x) for x in (args.interval, args.min_free_gib, args.batcher_max_rss_gib, args.heap_interval, args.heap_growth_gib)):
        parser.error('numeric settings must be finite')
    config = json.loads(args.config.read_text())
    if config.get('rpc') != [SEQUENCER]:
        parser.error('the local supervisor requires the devnet sequencer on port 8123')
    out = args.output
    out.mkdir(parents=True, exist_ok=True, mode=0o700)
    # One wrapper per output directory. The child separately locks its signing-key file.
    import fcntl
    if any(path.is_symlink() for path in out.iterdir()):
        parser.error('output directory must not contain symlinks')
    with (out / 'supervisor.lock').open('a') as lock:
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

        emit('supervisor_start', cliHelp=command(str(BINARY), 'stability-bench', '--help'),
             commits=command('git', 'rev-parse', 'HEAD'),
             images=command('docker', 'inspect', '--format', '{{.Name}} image={{.Image}} restarts={{.RestartCount}}', 'op-reth-seq', 'op-reth-rpc', 'op-batcher'),
             flashblockOffset=command('docker', 'exec', 'op-reth-seq', 'printenv', 'FLASHBLOCK_SEND_OFFSET_MS'))
        child = start_generator(args.config, out)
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
        metrics_failures = 0
        last_heap_time = last_heap_rss = 0
        next_sample = time.monotonic()
        try:
            while child.poll() is None:
                if time.monotonic() >= next_sample:
                    next_sample = time.monotonic() + args.interval
                    usage = shutil.disk_usage(out)
                    sample = dict(diskTotal=usage.total, diskUsed=usage.used, diskFree=usage.free,
                                  docker=command('docker', 'stats', '--no-stream', '--format', '{{json .}}', 'op-reth-seq', 'op-reth-rpc', 'op-batcher'),
                                  state=command('docker', 'inspect', '--format', '{{.Name}} status={{.State.Status}} restarts={{.RestartCount}}', 'op-reth-seq', 'op-reth-rpc', 'op-batcher'))
                    for name in ('sequencer', 'replica'):
                        try:
                            sample[name] = heads(name == 'replica')
                        except Exception as error:
                            # Keep the outage visible; the generator pauses on stale RPC observations.
                            sample[name] = {'error': str(error)}
                    emit('resources', **sample)
                    if args.require_devnet_running:
                        state = sample['state']
                        expected = ('/op-reth-seq status=running ', '/op-reth-rpc status=running ', '/op-batcher status=running ')
                        if state.get('exitCode') != 0 or not all(name in state.get('stdout', '') for name in expected):
                            emit('component_guard', state=state)
                            guard_failed = True
                            stop()
                    if args.batcher_metrics_url and not stopping.is_set():
                        try:
                            values = batcher_metrics()
                            metrics_failures = 0
                            rss = values['process_resident_memory_bytes']
                            emit('batcher_go', values=values)
                            print('{} batcher RSS={:.2f}GiB HeapAlloc={:.2f}GiB HeapReleased={:.2f}GiB'.format(
                                datetime.now(timezone.utc).isoformat(), rss / GIB,
                                values.get('go_memstats_heap_alloc_bytes', 0) / GIB,
                                values.get('go_memstats_heap_released_bytes', 0) / GIB), flush=True)
                            limit_hit = bool(args.batcher_max_rss_gib and rss >= args.batcher_max_rss_gib * GIB)
                            if limit_hit:
                                emit('batcher_rss_limit', rss=rss, thresholdGiB=args.batcher_max_rss_gib)
                                guard_failed = True
                                stop()
                            due = time.monotonic() - last_heap_time >= args.heap_interval
                            grew = rss - last_heap_rss >= args.heap_growth_gib * GIB
                            if args.batcher_pprof_url and (due or grew or limit_hit):
                                try:
                                    emit('heap_profile', **save_heap(out))
                                    last_heap_time, last_heap_rss = time.monotonic(), rss
                                except Exception as error:
                                    emit('heap_profile_error', error=str(error))
                                    # Evidence is required for this run; do not continue without it.
                                    guard_failed = True
                                    stop()
                            if limit_hit:
                                emit('batcher_guard_stop', result=command('docker', 'stop', '--time', '30', 'op-batcher', timeout=45))
                        except Exception as error:
                            metrics_failures += 1
                            emit('batcher_metrics_error', consecutive=metrics_failures, error=str(error))
                            if metrics_failures >= 3:
                                guard_failed = True
                                stop()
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
