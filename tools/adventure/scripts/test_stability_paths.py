import argparse
import importlib.util
from pathlib import Path
import tempfile
import runpy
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

    def test_generator_arguments(self):
        app = supervisor()
        config = paths.MODULE / 'testdata' / 'config-stability.json'
        with tempfile.TemporaryDirectory(prefix='run dir ') as tmp, patch.dict(
                'os.environ', {'ADVENTURE_RESULTS_ROOT': tmp}), patch.object(app.subprocess, 'Popen') as launch:
            output = Path(tmp).resolve() / 'run-1'
            app.start_generator(config, output)
            argv, options = launch.call_args
            self.assertEqual(argv[0], [str(paths.BINARY), 'stability-bench',
                                      f'--config-file={config}', f'--output={output}'])
            self.assertFalse(options['shell'])
            for bad_config, bad_out in ((config.parent / '--check.json', output),
                                        (config, output.parent / '--check'),
                                        (config, output.parent / 'run --check')):
                with self.assertRaises(argparse.ArgumentTypeError):
                    app.start_generator(bad_config, bad_out)
            launch.assert_called_once()

    def test_anvil_uses_bound_port(self):
        script = Path(__file__).with_name('test-stability-local.py')
        with tempfile.TemporaryDirectory() as tmp, patch.object(paths, 'local_directory', return_value=Path(tmp)), \
                patch('socket.socket') as socket, patch('subprocess.Popen', side_effect=OSError('stop before launch')) as launch:
            probe = socket.return_value.__enter__.return_value
            probe.getsockname.return_value = ('127.0.0.1', 18000)
            argv = ['test', '--binary', str(paths.BINARY), '--output', tmp, '--port', '018000']
            with patch('sys.argv', argv), self.assertRaisesRegex(OSError, 'stop before launch'):
                runpy.run_path(str(script), run_name='__main__')
            probe.bind.assert_called_once_with(('127.0.0.1', 18000))
            command = launch.call_args[0][0]
            self.assertIn('--port=18000', command)
            self.assertNotIn('018000', command)

    def test_no_redirect(self):
        handler = supervisor().NoRedirect()
        self.assertIsNone(handler.redirect_request(None, None, 302, '', {}, 'https://example.org'))


if __name__ == '__main__':
    unittest.main()
