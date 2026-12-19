"""Tries the Yale lock through the Bluetooth proxy, without butler or a server install.

    .venv/bin/python -m butler.try_lock            # connect and show the lock's state
    .venv/bin/python -m butler.try_lock --unlock   # then unlock it
    .venv/bin/python -m butler.try_lock --door 2   # the second door's lock

Reads the proxy and lock settings from secrets.env (or the environment). Stop butler on
the server first if it keeps failing: a lock takes one Bluetooth connection at a time.
"""

import argparse
import asyncio
import logging
import pathlib
import time

from butler.doors import LockSettings, lock_settings, var
from butler.lock import Lock
from butler.settings import read_settings


async def run(s: LockSettings, unlock: bool) -> None:
    lock = Lock(s.proxy_host, s.proxy_key, s.address, s.key, s.slot)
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
    p.add_argument("--door", type=int, default=1, help="which door's lock: 1 (default), 2, …")
    p.add_argument("--secrets", type=pathlib.Path, default=pathlib.Path("secrets.env"))
    p.add_argument("--debug", action="store_true", help="log the Bluetooth libraries' details")
    a = p.parse_args()
    logging.basicConfig(level=logging.DEBUG if a.debug else logging.WARNING, format="%(name)s: %(message)s")
    try:
        s = lock_settings(read_settings(a.secrets), a.door)
    except ValueError as e:
        p.error(f"{a.secrets}: {e}")
    if not s:
        p.error(f"no lock for door {a.door} in {a.secrets} ({var(a.door, 'LOCK_ADDRESS')} is empty)")
    try:
        asyncio.run(run(s, a.unlock))
    except TimeoutError:
        raise SystemExit("heard the lock but could not connect; try --debug") from None
    except LookupError as e:
        raise SystemExit(str(e)) from None


if __name__ == "__main__":
    main()
