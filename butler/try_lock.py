"""Tries the Yale lock through the Bluetooth proxy, without butler or a server install.

    .venv/bin/python -m butler.try_lock            # connect and show the lock's state
    .venv/bin/python -m butler.try_lock --unlock   # then unlock it

Reads the proxy and lock settings from secrets.env (or the environment). Stop butler on
the server first if it keeps failing: a lock takes one Bluetooth connection at a time.
"""

import argparse
import asyncio
import logging
import os
import pathlib
import time

from butler.lock import Lock

NEEDED = ("BUTLER_PROXY_HOST", "BUTLER_LOCK_ADDRESS", "BUTLER_LOCK_KEY", "BUTLER_LOCK_SLOT")


def read_settings(path: pathlib.Path) -> dict[str, str]:
    """KEY=value lines from secrets.env, overridden by the same names in the environment."""
    values = {}
    if path.exists():
        for line in path.read_text().splitlines():
            key, sep, value = line.partition("=")
            if sep and not key.lstrip().startswith("#"):
                values[key.strip()] = value.strip().strip('"')
    return values | {k: v for k, v in os.environ.items() if k.startswith("BUTLER_")}


async def run(s: dict[str, str], unlock: bool) -> None:
    lock = Lock(
        s["BUTLER_PROXY_HOST"],
        s.get("BUTLER_PROXY_KEY"),
        s["BUTLER_LOCK_ADDRESS"],
        s["BUTLER_LOCK_KEY"],
        int(s["BUTLER_LOCK_SLOT"]),
    )
    await lock.start()
    try:
        print("proxy connected; listening for the lock (up to 30 s)…")
        device = await lock.find()
        rssi = lock.signal()
        weak = " (weak: move the proxy closer, aim for -80 or more)" if rssi is not None and rssi < -85 else ""
        print(f"heard the lock: {device.name or device.address}, signal {rssi} dBm{weak}")
        print("connecting with the key…")
        start = time.monotonic()
        state, door = await lock.state()
        print(f"connected in {time.monotonic() - start:.1f} s; lock: {state}, door: {door}")
        if unlock:  # connected already, as during a call
            start = time.monotonic()
            await lock.unlock()
            print(f"unlocked in {time.monotonic() - start:.1f} s")
    finally:
        await lock.stop()


def main() -> None:
    p = argparse.ArgumentParser(prog="python -m butler.try_lock", description=__doc__.splitlines()[0])
    p.add_argument("--unlock", action="store_true", help="unlock the door after connecting")
    p.add_argument("--secrets", type=pathlib.Path, default=pathlib.Path("secrets.env"))
    p.add_argument("--debug", action="store_true", help="log the Bluetooth libraries' details")
    a = p.parse_args()
    logging.basicConfig(level=logging.DEBUG if a.debug else logging.WARNING, format="%(name)s: %(message)s")
    s = read_settings(a.secrets)
    if missing := [k for k in NEEDED if not s.get(k)]:
        p.error(f"missing in {a.secrets}: {', '.join(missing)}")
    try:
        asyncio.run(run(s, a.unlock))
    except TimeoutError:
        raise SystemExit("heard the lock but could not connect; try --debug") from None
    except LookupError as e:
        raise SystemExit(str(e)) from None


if __name__ == "__main__":
    main()
