import io
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from check_bindings import binding_differences, check_bindings


class BindingComparisonTests(unittest.TestCase):
    def compare(self, before, after):
        with tempfile.TemporaryDirectory() as temporary:
            roots = [Path(temporary) / name for name in ("expected", "generated")]
            for root, files in zip(roots, (before, after)):
                root.mkdir()
                for name, data in files.items():
                    target = root / name
                    target.parent.mkdir(parents=True, exist_ok=True)
                    target.write_bytes(data)
            return binding_differences(*roots)

    def test_identical_output_and_cross_platform_line_endings(self):
        self.assertEqual(self.compare({"api/service.js": b"one\r\ntwo\r\n"},
                                      {"api/service.js": b"one\ntwo\n"}), [])

    def test_changed_method_signature_is_rejected(self):
        self.assertEqual(self.compare({"service.js": b"function Save(id) {}"},
                                      {"service.js": b"function Save(id, name) {}"}),
                         ["Changed generated file: service.js"])

    def test_missing_and_additional_generated_files_are_rejected(self):
        self.assertEqual(self.compare({"old.js": b"old"}, {"new.js": b"new"}),
                         ["Missing generated file: old.js", "Untracked generated file: new.js"])

    def test_empty_output_is_rejected(self):
        for before, after in (({}, {}), ({"service.js": b"x"}, {}), ({}, {"service.js": b"x"})):
            with self.subTest(before=before, after=after):
                self.assertIn("Binding output must contain files in both directories.", self.compare(before, after))

    def test_generator_is_isolated_and_drift_never_rewrites_workspace(self):
        for generated, expected_result in ((b"original", 0), (b"changed", 1)):
            with self.subTest(generated=generated), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                expected = root / "frontend/src/bindings/service.js"
                expected.parent.mkdir(parents=True)
                expected.write_bytes(b"original")
                outputs = []

                def generate(command, cwd, check):
                    self.assertEqual(command[:8], ["pinned-wails3", "generate", "bindings",
                                                  "-clean=true", "-f", "-tags desktop", "-names", "-d"])
                    self.assertEqual(command[-1], "./cmd/vane")
                    self.assertEqual(cwd, root)
                    self.assertTrue(check)
                    output = Path(command[8])
                    self.assertNotEqual(output, expected.parent)
                    output.mkdir()
                    (output / "service.js").write_bytes(generated)
                    outputs.append(output)

                with patch("check_bindings.ROOT", root), patch("check_bindings.subprocess.run", side_effect=generate), \
                        patch("sys.stdout", new_callable=io.StringIO), patch("sys.stderr", new_callable=io.StringIO):
                    self.assertEqual(check_bindings("pinned-wails3"), expected_result)
                self.assertEqual(expected.read_bytes(), b"original")
                self.assertEqual(len(outputs), 1)
                self.assertFalse(outputs[0].exists(), "isolated output is removed after comparison")
