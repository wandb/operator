"""Customer release versions. Nightly, dev and legacy tags never enter this ordering."""

import re

NUMBER = r"(0|[1-9][0-9]*)"
VERSION = re.compile(rf"2\.{NUMBER}\.{NUMBER}(?:-(beta|rc)\.{NUMBER})?")


def order(version):
    match = VERSION.fullmatch(version)
    if not match:
        raise ValueError(f"Invalid v2 release version: {version}")
    minor, patch, channel, iteration = match.groups()
    return int(minor), int(patch), {None: 2, "rc": 1, "beta": 0}[channel], int(iteration or 0)


def latest_in_minor(tags, version):
    minor = order(version)[0]
    return max((v for v in tags if VERSION.fullmatch(v) and order(v)[0] == minor),
               key=order, default=None)


def check_version(tags, version):
    previous = latest_in_minor(tags, version)
    if previous is not None and order(version) <= order(previous):
        raise ValueError(f"{version} must be newer than {previous}. Choose a new version.")


def check_default(previous, target, chart):
    if order(target) < order(previous):
        raise ValueError(f"Chart would downgrade operator {previous} to {target}")
    if order(chart)[2] == 2 and order(target)[2] != 2:
        raise ValueError("A stable chart requires a stable operator")


def chart_neighbors(tags, target):
    current = order(target)
    published = sorted((version for version in tags if VERSION.fullmatch(version)), key=order)
    previous = next((version for version in reversed(published) if order(version) < current), None)
    following = next((version for version in published if order(version) > current), None)
    return previous, following
