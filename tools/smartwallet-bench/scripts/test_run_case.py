"""Exercise monitoring with the Python 3.6 subprocess keyword contract."""
import contextlib
import importlib.util
import io
import itertools
import json
import pathlib
import tempfile
import types
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location(
    "run_case", str(pathlib.Path(__file__).with_name("run-case.py")))
runner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runner)


class MonitorCompatibilityTest(unittest.TestCase):
    def test_successful_observation_with_python36_subprocess_keywords(self):
        # Deliberately omit the newer text= keyword. Reintroducing it makes this fail.
        def check_output(command, universal_newlines=False):
            self.assertTrue(universal_newlines)
            return "true\n"

        def request(url, payload=None):
            if url.endswith("/metrics"):
                return b"process_resident_memory_bytes 1073741824\n"
            if "pprof" in url:
                return b"test-heap"
            return json.dumps({"result": {
                "unsafe_l2": {"number": 101}, "local_safe_l2": {"number": 100}
            }}).encode()

        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            manifest, config = root / "manifest.json", root / "config.json"
            manifest.write_text("{}")
            config.write_text("{}")
            output = root / "results"
            process = mock.Mock(returncode=0)
            process.poll.return_value = 0
            argv = ["run-case.py", "--manifest", str(manifest), "--config", str(config),
                    "--output", str(output), "--minutes", "1"]
            with mock.patch("sys.argv", argv), \
                    mock.patch.object(runner.subprocess, "check_output", side_effect=check_output), \
                    mock.patch.object(runner.subprocess, "run"), \
                    mock.patch.object(runner.subprocess, "Popen", return_value=process), \
                    mock.patch.object(runner, "request", side_effect=request), \
                    mock.patch.object(runner.shutil, "disk_usage", return_value=types.SimpleNamespace(free=100 * 2**30)), \
                    mock.patch.object(runner.time, "monotonic", side_effect=itertools.count(0, 1000)), \
                    mock.patch.object(runner.time, "sleep"), \
                    mock.patch.object(runner.signal, "signal"), \
                    contextlib.redirect_stdout(io.StringIO()):
                with self.assertRaises(SystemExit) as stopped:
                    runner.main()
            self.assertEqual(stopped.exception.code, 0)
            rows = [json.loads(line) for line in (output / "observer.jsonl").read_text().splitlines()]
            self.assertTrue(rows)
            self.assertTrue(all("observerError" not in row for row in rows))
            self.assertEqual(rows[0]["gap"], 1)
            self.assertEqual(rows[0]["rssGiB"], 1)
            process.send_signal.assert_not_called()


if __name__ == "__main__":
    unittest.main()
