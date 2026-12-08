"""Plan and publish new, versioned Stable packages from a signed release commit."""

import argparse
import json
from pathlib import Path
import re
import subprocess
import sys
import tempfile

import pipeline
from dev_plan import git
from product_versions import PLAIN, PREFIXES, product_identity, stable_builds
from stable_plan import preview, version_parts

TITLES = {"android-generic": "Android Display", "biscuit": "Biscuit ARM64"}
REPOSITORY = pipeline.REPOSITORY


def plan(source, target, releases):
    pipeline.require(re.fullmatch(r"[0-9a-f]{40}", source), "expected an exact release commit")
    pipeline.require(git("show", "-s", "--format=%s", source).startswith("chore(release): "),
                     "dispatch from the signed chore(release) commit")
    policy = stable_builds(source)
    version = policy["versions"].get(target) if policy else None
    pipeline.require(version, f"no Stable version selected for {target}")
    parent = git("rev-parse", f"{source}^1")
    previous_policy = stable_builds(parent)
    pipeline.require(not previous_policy or previous_policy["versions"].get(target) != version,
                     "select the new version in the release commit")
    prefix = f"{PREFIXES[target]}-v"
    tag = prefix + version
    published = sorted((r for r in releases if not r["draft"] and not r["prerelease"]
                        and re.fullmatch(rf"{prefix}{PLAIN}", r["tag_name"])),
                       key=lambda r: version_parts(r["tag_name"].removeprefix(prefix)), reverse=True)
    current = published[0] if published and published[0]["tag_name"] == tag else None
    if current:
        pipeline.require(current["immutable"] and git("rev-parse", f"refs/tags/{tag}^{{commit}}") == source,
                         "existing Stable version does not belong to this release commit")
        published = published[1:]
    pipeline.require(published and published[0]["immutable"], "no previous immutable Stable release for this product")
    previous_tag = published[0]["tag_name"]
    previous = previous_tag.removeprefix(prefix)
    baseline = git("rev-parse", f"refs/tags/{previous_tag}^{{commit}}")
    notes_path = f"release/changelogs/{tag}.md"
    decisions_path = f"release/changelogs/{tag}.json"
    pipeline.require(git("diff", "--name-only", parent, source, "--", notes_path) == notes_path,
                     f"include curated notes in the release commit at {notes_path}")
    notes = git("show", f"{source}:{notes_path}")
    pipeline.require(notes.strip(), "curated release notes are empty")
    decisions = (json.loads(git("show", f"{source}:{decisions_path}"))
                 if git("ls-tree", source, "--", decisions_path) else None)
    registry = json.loads(git("show", f"{source}:release/targets.json"))
    calculated = preview(target, source, baseline, registry, previous=previous, decisions=decisions)
    pipeline.require(not calculated["review_commits"], "resolve ambiguous bumps in " + decisions_path + ": "
                     + ", ".join(calculated["review_commits"]))
    pipeline.require(calculated["version"] == version,
                     f"Stable version must match Conventional Commits ({calculated['version'] or 'no bump'}), not {version}")
    product_identity(source, target, version)
    notes += f"\n\n[Full commit history since {previous_tag}](https://github.com/{REPOSITORY}/compare/{baseline}...{source})"
    pipeline.require(len(notes.encode()) <= pipeline.MAX_CHANGELOG_BYTES,
                     "shorten the curated notes so Stable OTA can show the full notes and history link")
    return {"source": source, "target": target, "version": version, "tag": tag, "notes": notes,
            "current": current}


def publish(release, releases, directory, public_key, receipt_sha256, certificate):
    receipt = pipeline.verify(directory, public_key, receipt_sha256)
    version, tag = release["version"], release["tag"]
    pipeline.require((receipt["target"], receipt["source"], receipt["built_channel"], receipt["display_version"]) ==
                     (release["target"], release["source"], "stable", version),
                     "expected the signed, versioned Stable build from this release commit")
    if release["target"] == "android-generic":
        inspected = pipeline.inspect_artifact(receipt, directory / receipt["artifact"]["name"])
        pipeline.require(inspected == receipt["compatibility"] and inspected["certificate_sha256"] == certificate,
                         "APK identity or certificate differs from the pinned Stable build")
    title = f"{TITLES[release['target']]} {version}"
    assets = sorted(directory.iterdir())
    published = release["current"]
    if published:
        pipeline.require(published["body"].strip() == release["notes"], "published notes differ from the signed release commit")
    else:
        pipeline.require(not any(r["tag_name"] == tag for r in releases),
                         "release draft already exists; inspect it before retrying")
        pipeline.require(not git("tag", "--list", tag), "release tag already exists; never retarget it")
        pipeline.run("gh", "release", "create", tag, "--repo", REPOSITORY, "--target", release["source"],
                     "--draft", "--title", title, "--notes", release["notes"], *map(str, assets))

    with tempfile.TemporaryDirectory() as temporary:
        pipeline.run("gh", "release", "download", tag, "--repo", REPOSITORY, "--dir", temporary)
        pipeline.require(sorted((pipeline.record(p) for p in Path(temporary).iterdir()), key=lambda r: r["name"]) ==
                         [pipeline.record(p) for p in assets], "GitHub release assets differ from the signed build")
    if not published:
        pipeline.run("gh", "release", "edit", tag, "--repo", REPOSITORY, "--draft=false", "--prerelease=false", "--latest=false")
    published = json.loads(pipeline.run("gh", "api", f"repos/{REPOSITORY}/releases/tags/{tag}"))
    ref = json.loads(pipeline.run("gh", "api", f"repos/{REPOSITORY}/git/ref/tags/{tag}"))["object"]
    pipeline.require(published["immutable"] and not published["prerelease"] and not published["draft"] and
                     published["body"].strip() == release["notes"] and
                     (ref["type"], ref["sha"]) == ("commit", release["source"]),
                     "published Stable release does not match the signed commit; do not activate OTA")
    print(published["html_url"])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source")
    parser.add_argument("target", choices=TITLES)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("plan")
    publish_args = commands.add_parser("publish")
    publish_args.add_argument("directory", type=Path)
    publish_args.add_argument("--public-key", type=Path, required=True)
    publish_args.add_argument("--receipt-sha256", required=True)
    publish_args.add_argument("--certificate", default="")
    args = parser.parse_args()
    pages = json.loads(pipeline.run("gh", "api", "--paginate", "--slurp", f"repos/{REPOSITORY}/releases?per_page=100"))
    releases = [release for page in pages for release in page]
    release = plan(args.source, args.target, releases)
    if args.command == "plan":
        print(json.dumps(release))
    else:
        publish(release, releases, args.directory, args.public_key, args.receipt_sha256, args.certificate)


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as error:
        print(error.stderr.decode().strip() if error.stderr else error, file=sys.stderr)
        sys.exit(1)
    except (ValueError, OSError) as error:
        sys.exit(f"Stable release refused: {error}")
