#!/usr/bin/env python3
"""Render a requirement draft, or search and file it when explicitly requested."""

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
TEMPLATE = ROOT / ".github/ISSUE_TEMPLATE/requirement.md"


def text(value):
    if not value.strip():
        raise argparse.ArgumentTypeError("must not be blank")
    return value.strip()


def line(value):
    if value.splitlines() != [value]:
        raise argparse.ArgumentTypeError("must be a single line")
    return text(value)


def render(args):
    # Fill the checked-in template, never interpreting the supplied prose as template markup.
    template = TEMPLATE.read_text(encoding="utf-8")
    template = re.sub(r"\A---\n.*?\n---\n", "", template, count=1, flags=re.S)
    template = re.sub(r"<!--.*?-->", "", template, flags=re.S)
    decision, *sections = re.split(r"^## (.+)$", template.strip(), flags=re.M)
    fields = {
        "Problem": args.problem,
        "Expected outcome": args.outcome,
        "Acceptance": "\n".join("- [ ] " + check for check in args.check),
        "Source (optional)": args.source,
    }
    headings = sections[::2]
    if decision.strip() != "Decision: Pending" or sorted(headings) != sorted(fields):
        raise ValueError("unrecognized requirement template; review it before filing")
    parts = ["Decision: Approved" if args.approved else decision.strip()]
    for heading in headings:
        if fields[heading]:
            parts.extend(["## " + heading, fields[heading]])
    return "\n\n".join(parts) + "\n"


def gh(*args, body=None):
    env = os.environ.copy()
    env.pop("GH_REPO", None)  # Resolve the repository from this checkout, not the caller's override.
    return subprocess.run(["gh", "issue", *args], cwd=ROOT, env=env, input=body or "",
                          encoding="utf-8", stdout=subprocess.PIPE, check=True).stdout


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--draft", action="store_true", help="print the draft without contacting GitHub (default)")
    mode.add_argument("--publish", action="store_true", help="search all issue states, then file if not covered")
    parser.add_argument("--title", required=True, type=line, help="one-line English title")
    parser.add_argument("--problem", required=True, type=text, help="who is affected and why, in English")
    parser.add_argument("--outcome", required=True, type=text, help="requested outcome or open question, in English")
    parser.add_argument("--check", action="append", type=line, default=[], help="an agreed acceptance check (repeatable)")
    parser.add_argument("--source", type=text, help="relevant public issue or discussion link")
    parser.add_argument("--approved", action="store_true", help="a human explicitly approved implementation; requires --check")
    parser.add_argument("--keywords", type=line, help="duplicate search terms (required to publish)")
    parser.add_argument("--distinct-from", action="append", default=[], metavar="URL",
                        help="a search hit already reviewed and found not to cover this request (repeatable)")
    args = parser.parse_args()
    if args.approved and not args.check:
        parser.error("approved work needs at least one agreed --check")
    if args.publish and not args.keywords:
        parser.error("--publish requires --keywords for the duplicate search")

    body = render(args)
    if not args.publish:
        print(args.title + "\n\n" + body, end="")
        return 0

    limit = 100
    hits = json.loads(gh("list", "--state", "all", "--search", args.keywords, "--json", "url,title", "--limit", str(limit)))
    if not isinstance(hits, list):
        raise ValueError("expected a list of issues from gh")
    if len(hits) >= limit:
        raise ValueError("too many search results; narrow --keywords and review again")
    remaining = [hit for hit in hits if hit["url"] not in args.distinct_from]
    if remaining:
        print("Not filed. Return the covering URL, or retry with --distinct-from URL for each unrelated hit:", file=sys.stderr)
        for hit in remaining:
            print(hit["title"], hit["url"], sep="\t", file=sys.stderr)
            print(hit["url"])
        return 1
    print(gh("create", "--title", args.title, "--body-file", "-", body=body), end="")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, KeyError, TypeError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
