import argparse
import importlib.util
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import stability_paths as paths


def supervisor():
    spec = importlib.util.spec_from_file_location('supervisor', Path(__file__).with_name('run-stability.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class StabilityInputs(unittest.TestCase):
    def test_binary(self):
        self.assertEqual(paths.binary_path(paths.BINARY), str(paths.BINARY))
        for value in ('--help', '/bin/sh', paths.MODULE / 'other' / 'adventure'):
            with self.assertRaises(argparse.ArgumentTypeError):
                paths.binary_path(value)

    def test_config_scope(self):
        config = paths.MODULE / 'testdata' / 'config-stability.json'
        self.assertEqual(paths.config_path(config), config)
        for value in (config.parent / '../other.json', config.with_suffix('.txt'), '/other.json'):
            with self.assertRaises(argparse.ArgumentTypeError):
                paths.config_path(value)

    def test_run_directory(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            with patch.dict('os.environ', {'ADVENTURE_RESULTS_ROOT': str(root)}):
                self.assertEqual(paths.run_directory(root / 'run-1'), root / 'run-1')
                (root / 'link').symlink_to(root.parent)
                for value in (root, root / '..', root / 'link', root / 'link' / 'run'):
                    with self.assertRaises(argparse.ArgumentTypeError):
                        paths.run_directory(value)

    def test_port(self):
        self.assertEqual(paths.local_port('18596'), 18596)
        for value in ('0', '-1', '65536', '80'):
            with self.assertRaises(argparse.ArgumentTypeError):
                paths.local_port(value)

    def test_reject_untrusted_endpoints_before_io(self):
        app = supervisor()
        for flag in ('--replica-rpc', '--batcher-metrics-url', '--batcher-pprof-url'):
            argv = ['runner', '-f', str(paths.MODULE / 'testdata/config.json'),
                    '--output', '/data/cliff/bench-results/test', flag, 'file:///tmp/not-a-node']
            with patch.dict('os.environ', {'ADVENTURE_RESULTS_ROOT': '/data/cliff/bench-results'}), \
                    patch('sys.argv', argv), patch('sys.stderr'), patch.object(Path, 'read_text') as read:
                with self.assertRaises(SystemExit) as failure:
                    app.main()
                self.assertEqual(failure.exception.code, 2)
                read.assert_not_called()

    def test_no_redirect(self):
        handler = supervisor().NoRedirect()
        self.assertIsNone(handler.redirect_request(None, None, 302, '', {}, 'https://example.org'))


if __name__ == '__main__':
    unittest.main()
