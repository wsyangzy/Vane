"""Compare isolated Wails output with checked-in bindings without rewriting them."""

import argparse
import subprocess
import sys
import tempfile
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]


def binding_differences(expected, generated):
    def snapshot(directory):
        return {
            path.relative_to(directory).as_posix(): path.read_bytes().replace(b"\r\n", b"\n")
            for path in directory.rglob("*") if path.is_file()
        }

    before, after = snapshot(expected), snapshot(generated)
    differences = []
    if not before or not after:
        differences.append("Binding output must contain files in both directories.")
    differences.extend(f"Missing generated file: {name}" for name in sorted(before.keys() - after.keys()))
    differences.extend(f"Untracked generated file: {name}" for name in sorted(after.keys() - before.keys()))
    differences.extend(
        f"Changed generated file: {name}"
        for name in sorted(before.keys() & after.keys()) if before[name] != after[name]
    )
    return differences


def check_bindings(generator="wails3"):
    with tempfile.TemporaryDirectory(prefix="vane-bindings-") as temporary:
        output = Path(temporary) / "bindings"
        # Match build/Taskfile.yml, with only the destination changed to an isolated directory.
        subprocess.run([
            generator, "generate", "bindings", "-clean=true", "-f", "-tags desktop",
            "-names", "-d", str(output), "./cmd/vane",
        ], cwd=ROOT, check=True)
        differences = binding_differences(ROOT / "frontend/src/bindings", output)
        if differences:
            print("\n".join(differences), file=sys.stderr)
            print("Regenerate and review bindings with wails3 task common:generate:bindings.", file=sys.stderr)
            return 1
    print("Wails bindings match isolated generation.")
    return 0


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--generator", default="wails3", help="Path to the pinned Wails executable")
    args = parser.parse_args()
    try:
        sys.exit(check_bindings(args.generator))
    except (OSError, subprocess.CalledProcessError) as error:
        parser.exit(1, f"Binding generation failed: {error}\n")
