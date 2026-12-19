"""Prints the QR code that pairs a phone's Butler app with this butler.

    set -a; . /etc/butler/secrets.env; /opt/butler/bin/python -m butler.pair   # on the server
    .venv/bin/python -m butler.pair                                            # from secrets.env here

The code holds the web token, so it is printed to the terminal only, never logged.
Anyone who scans it can answer the door and unlock it.
"""

import argparse
import pathlib
import sys
from urllib.parse import urlencode

import segno

from .settings import read_settings


def pairing_link(host: str, token: str) -> str:
    """butler://pair?host=<name[:port]>&token=<token>; the app connects to https://<host>."""
    if not host or "/" in host or len(token) < 16:
        raise ValueError("BUTLER_HOST must be the certificate's name and BUTLER_WEB_TOKEN at least 16 characters")
    return "butler://pair?" + urlencode({"host": host, "token": token})


def main() -> None:
    p = argparse.ArgumentParser(prog="python -m butler.pair", description=__doc__.split("\n\n")[0])
    p.add_argument("--secrets", type=pathlib.Path, default=pathlib.Path("secrets.env"))
    a = p.parse_args()
    s = read_settings(a.secrets)
    try:
        link = pairing_link(s.get("BUTLER_HOST", ""), s.get("BUTLER_WEB_TOKEN", ""))
    except ValueError as e:
        sys.exit(f"butler.pair: {e}")
    segno.make(link, error="m").terminal(compact=True)
    print("Scan this with the Butler app on the phone (Pair with butler).")


if __name__ == "__main__":
    main()
