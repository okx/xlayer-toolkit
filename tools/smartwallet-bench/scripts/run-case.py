#!/usr/bin/env python3
"""Run one prepared devnet arm and retain metrics through recovery."""
import argparse
import datetime as dt
import json
import pathlib
import shutil
import signal
import subprocess
import time
import urllib.request


def request(url, payload=None):
    data = None if payload is None else json.dumps(payload).encode()
    req = urllib.request.Request(url, data, {"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=10) as response:
        return response.read()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--manifest", required=True)
    parser.add_argument("--config", required=True)
    parser.add_argument("--output", required=True)
    parser.add_argument("--tps", type=int, default=100)
    parser.add_argument("--minutes", type=int, default=10)
    parser.add_argument("--workers", type=int, default=512)
    args = parser.parse_args()
    if args.tps <= 0 or args.minutes <= 0 or not 1 <= args.workers <= 4096:
        parser.error("positive rate and duration, and 1..4096 workers are required")
    root = pathlib.Path(__file__).resolve().parents[2] / "adventure"
    out = pathlib.Path(args.output).resolve()
    out.mkdir(parents=True, exist_ok=False)
    start = dt.datetime.now(dt.timezone.utc).isoformat()
    (out / "start-utc.txt").write_text(start + "\n")
    shutil.copyfile(args.manifest, out / "manifest.json")
    subprocess.run(["docker", "cp", "op-batcher:/app/op-batcher/bin/op-batcher", str(out / "op-batcher")], check=True)
    with (out / "batcher-image-id.txt").open("w") as info:
        subprocess.run(["docker", "inspect", "--format", "{{.Image}}", "op-batcher"], stdout=info, check=True)
    command = [str(root / "smartwallet-bench"), "run", "--manifest", str(pathlib.Path(args.manifest).resolve()),
               "--config", str(pathlib.Path(args.config).resolve()), "--output", str(out),
               "--accounts", "20000", "--tps", str(args.tps), "--workers", str(args.workers),
               "--duration", f"{args.minutes}m"]
    if shutil.disk_usage(out).free < 30 * 2**30:
        raise SystemExit("Less than 30 GiB free; load was not started")
    launcher = (out / "launcher.log").open("w")
    process = subprocess.Popen(command, cwd=root, stdout=launcher, stderr=subprocess.STDOUT)
    stop_at = None
    stop_reason = None
    recovery_until = None
    last_heap = time.monotonic()
    observer_failures = 0

    def stop(*_):
        nonlocal stop_at, stop_reason
        if stop_at is None and process.poll() is None:
            stop_at = time.monotonic()
            if stop_reason is None:
                stop_reason = "signal"
            process.send_signal(signal.SIGINT)

    signal.signal(signal.SIGINT, stop)
    signal.signal(signal.SIGTERM, stop)
    print(f"Started {args.tps} UserOperations/s; results in {out}", flush=True)
    with (out / "observer.jsonl").open("w") as log:
        while True:
            now = time.monotonic()
            stamp = dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
            row = {"time": stamp}
            if shutil.disk_usage(out).free < 30 * 2**30:
                row["guard"] = "disk-limit"
                stop_reason = row["guard"]
                stop()
            try:
                running = subprocess.check_output(["docker", "inspect", "--format", "{{.State.Running}}", "op-batcher"], universal_newlines=True).strip()
                if running != "true":
                    raise RuntimeError("op-batcher is not running")
                raw = request("http://127.0.0.1:17300/metrics")
                (out / f"metrics-{stamp}.prom").write_bytes(raw)
                values = {}
                for line in raw.decode().splitlines():
                    if not line or line.startswith("#"):
                        continue
                    name, value = line.split()[:2]
                    if "{" not in name:
                        values[name] = float(value)
                row["rssGiB"] = values.get("process_resident_memory_bytes", 0) / 2**30
                row["heapGiB"] = values.get("go_memstats_heap_alloc_bytes", 0) / 2**30
                row["channels"] = values.get("op_batcher_default_channel_queue_length")
                if row["rssGiB"] >= 12 or shutil.disk_usage(out).free < 30 * 2**30:
                    row["guard"] = "rss-or-disk-limit"
                    stop_reason = row["guard"]
                    stop()
                sync = json.loads(request("http://127.0.0.1:19545", {
                    "jsonrpc": "2.0", "id": 1, "method": "optimism_syncStatus", "params": []}))
                sync = sync["result"]
                row["unsafe"] = sync["unsafe_l2"]["number"]
                row["safe"] = sync["local_safe_l2"]["number"]
                row["gap"] = row["unsafe"] - row["safe"]
                if now - last_heap >= 300 and process.poll() is None:
                    (out / f"heap-{stamp}.gc.pb.gz").write_bytes(
                        request("http://127.0.0.1:16060/debug/pprof/heap?gc=1"))
                    last_heap = now
                observer_failures = 0
            except Exception as error:
                row["observerError"] = str(error)
                observer_failures += 1
                if observer_failures >= 3:
                    row["guard"] = "observer-unavailable"
                    stop_reason = row["guard"]
                    stop()
            log.write(json.dumps(row) + "\n")
            log.flush()
            print(json.dumps(row), flush=True)
            if stop_at is not None and now - stop_at > 420 and process.poll() is None:
                process.kill()
            if process.poll() is not None:
                if recovery_until is None:
                    recovery_until = now + (600 if process.returncode == 0 and stop_reason is None else 0)
                    print(f"Load exit {process.returncode}; recovery observation follows", flush=True)
                if now >= recovery_until:
                    break
            time.sleep(15)
    launcher.close()
    for container in ("op-batcher", "op-seq"):
        with (out / f"{container}.log").open("w") as log:
            subprocess.run(["docker", "logs", "--since", start, container], stdout=log,
                           stderr=subprocess.STDOUT, check=False)
    (out / "exit-code.txt").write_text(str(process.returncode) + "\n")
    with (out / "report.json").open("w") as report:
        subprocess.run([str(root / "smartwallet-bench"), "report", "--output", str(out)], cwd=root,
                       stdout=report, check=True)
    (out / "stop-reason.json").write_text(json.dumps({"reason": stop_reason, "loadExitCode": process.returncode}) + "\n")
    raise SystemExit(process.returncode if stop_reason is None else 2)


if __name__ == "__main__":
    main()
