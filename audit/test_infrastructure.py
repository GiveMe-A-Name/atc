"""Offline regression: python3 -IB audit/test_infrastructure.py (macOS; no model calls)."""
import gzip
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
from grade import HERE, checkout, dependencies, grade_artifact


class GradingInfrastructureTest(unittest.TestCase):
    def test_distinguish_unusable_package_from_broken_patch(self):
        evidence = json.loads(gzip.decompress((HERE / 'rerun-evidence.json.gz').read_bytes()))
        with tempfile.TemporaryDirectory(prefix='long-artifact-path-') as work, dependencies() as modules:
            for label in ('P5', 'P6'):
                with self.subTest(label=label):
                    run = Path(work) / label
                    repo = run / 'repo'
                    checkout(repo, 'C')  # identical historical Go tree, no skill needed to build it
                    patch = evidence['submissions'][label]['diff']
                    subprocess.run(['git', 'apply', '-'], cwd=repo, input=patch, text=True, check=True)
                    if label == 'P5':
                        with self.assertRaisesRegex(RuntimeError, 'unmodified internal/tui tests also failed'):
                            grade_artifact(run, modules)
                    else:
                        row = grade_artifact(run, modules)
                        self.assertEqual(row['probes'], evidence['submissions'][label]['probes'])
                        self.assertFalse(row['changed_test_packages_passed'])


if __name__ == '__main__':
    unittest.main()
