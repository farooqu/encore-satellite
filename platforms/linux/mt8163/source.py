"""Fetch the pinned kernel.org archive or prepare the shared MT8163 source."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess

HERE = Path(__file__).resolve().parent
PIN = json.loads((HERE / "source.json").read_text())


def verify(archive):
    with archive.open("rb") as source:
        if hashlib.file_digest(source, "sha256").hexdigest() != PIN["sha256"]:
            raise ValueError("kernel.org source archive SHA-256 mismatch")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("fetch").add_argument("archive", type=Path)
    prepare = commands.add_parser("prepare")
    prepare.add_argument("archive", type=Path)
    prepare.add_argument("source", type=Path)
    prepare.add_argument("board_patches", nargs="*", type=Path)
    args = parser.parse_args()
    if args.command == "fetch":
        if not args.archive.exists():
            args.archive.parent.mkdir(parents=True, exist_ok=True)
            partial = args.archive.with_name(args.archive.name + ".part")
            subprocess.run(["curl", "-fsSL", "--retry", "3", "-o", partial, PIN["url"]], check=True)
            verify(partial)
            partial.replace(args.archive)
        else:
            verify(args.archive)
        return

    verify(args.archive)
    source = args.source.resolve()
    source.mkdir()
    subprocess.run(["tar", "-xf", args.archive, "--strip-components=1", "-C", source], check=True)
    # The extraction can be inside Encore's Git checkout, but is not part of it.
    env = dict(os.environ, GIT_CEILING_DIRECTORIES=str(source.parent))
    for patch in [*sorted((HERE / "patches").glob("*.patch")), *args.board_patches]:
        subprocess.run(["git", "apply", "--whitespace=nowarn", patch.resolve()], cwd=source, env=env, check=True)


if __name__ == "__main__":
    main()
