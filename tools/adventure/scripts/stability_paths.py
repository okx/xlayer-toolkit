"""Trusted local paths for the stability CLI wrappers."""
import argparse
import os
from pathlib import Path
import re

MODULE = Path(__file__).resolve().parents[1]
BINARY = MODULE / 'adventure'


def binary_path(value):
    if BINARY.is_symlink() or Path(value).resolve() != BINARY:
        raise argparse.ArgumentTypeError('use the adventure binary in tools/adventure')
    return str(BINARY)


def config_path(value):
    path = Path(value)
    root = MODULE / 'testdata'
    if (root.is_symlink() or path.parent.resolve() != root or path.is_symlink()
            or not re.fullmatch(r'[a-zA-Z0-9_-][a-zA-Z0-9_.-]*\.json', path.name)):
        raise argparse.ArgumentTypeError('expected a JSON file directly under testdata')
    return root / path.name


def run_directory(value):
    root = Path(os.environ.get('ADVENTURE_RESULTS_ROOT', '/data/cliff/bench-results')).resolve()
    return child_directory(root, value)


def child_directory(root, value):
    path = Path(value)
    if (path.parent.resolve() != root or path.is_symlink()
            or not re.fullmatch(r'[a-zA-Z0-9_-][a-zA-Z0-9_.-]*', path.name)):
        raise argparse.ArgumentTypeError(f'expected a run directory directly under {root}')
    return root / path.name


def local_directory(value):
    path = MODULE.parents[1] / '.scratch-stability-local'
    if path.is_symlink() or Path(value).resolve() != path:
        raise argparse.ArgumentTypeError('use the repository .scratch-stability-local directory')
    return path


def local_port(value):
    port = int(value)
    if not 1024 <= port <= 65535:
        raise argparse.ArgumentTypeError('expected a port between 1024 and 65535')
    return port
