"""Reads settings for the command-line helpers (try_lock, pair)."""

import os
import pathlib


def read_settings(path: pathlib.Path) -> dict[str, str]:
    """KEY=value lines from secrets.env, overridden by the same names in the environment."""
    values = {}
    if path.exists():
        for line in path.read_text().splitlines():
            key, sep, value = line.partition("=")
            if sep and not key.lstrip().startswith("#"):
                values[key.strip()] = value.strip().strip('"')
    return values | {k: v for k, v in os.environ.items() if k.startswith("BUTLER_")}
