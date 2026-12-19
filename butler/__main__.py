"""butler: answers the KV8413 door stations' calls on your phones, and
unlocks the Yale locks.

    python -m butler --door <door-ip>:5065 --local-ip <this-machine-lan-ip>

Then open the link it prints. Settings can also come from the environment
(see deploy/secrets.env.example); secrets only ever do. More doors, and the locks,
come from the environment only (butler/doors.py).
"""

import argparse
import asyncio
import contextlib
import ipaddress
import logging
import os
import secrets
import signal
import ssl
from pathlib import Path

import aiohttp
from aiohttp import web

from . import doors
from .calls import Calls
from .door import Door
from .fcm import Fcm
from .history import History
from .phones import Phones
from .ringer import Ringer
from .web import Server

log = logging.getLogger("butler")
env = os.environ.get
SIP_STEP, MEDIA_STEP = 2, 10  # door n's ports: --sip-port + 2(n-1), --media-port + 10(n-1)


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(prog="butler", description=__doc__.split("\n\n")[0])
    p.add_argument("--door", help="the first door's SIP server, host:5065 (or BUTLER_DOOR)")
    p.add_argument("--local-ip", default=env("BUTLER_LOCAL_IP"), help="this machine's LAN IP")
    p.add_argument("--media-port", type=int, default=40000, help="RTP port for audio; video uses the port 2 above")
    p.add_argument("--sip-port", type=int, default=5060, help="the first door's SIP port; door n uses 2(n-1) above")
    p.add_argument("--listen", default="127.0.0.1:8080", help="address for the call page, host:port")
    p.add_argument("--host", default=env("BUTLER_HOST"), help="the name in the printed link (the certificate's name)")
    p.add_argument("--tls-cert", type=Path, help="HTTPS certificate (PEM, full chain), reloaded when renewed")
    p.add_argument("--tls-key", type=Path, help="the private key for --tls-cert")
    p.add_argument("--data", type=Path, default=env("BUTLER_DATA"), help="folder for push alert keys and phones")
    p.add_argument("--trace", action="store_true", help="log every raw SIP message")
    p.add_argument("--debug", action="store_true", help="verbose logging")
    a = p.parse_args(argv)
    try:
        a.doors = doors.read(os.environ, a.door)
    except ValueError as e:
        p.error(str(e))
    try:
        ipaddress.ip_address(a.local_ip or "")
    except ValueError:
        p.error(f"--local-ip must be this machine's LAN IP address, got {a.local_ip!r}")
    if bool(a.tls_cert) != bool(a.tls_key):
        p.error("--tls-cert and --tls-key go together")
    if env("BUTLER_FCM_ACCOUNT") and not a.data:
        p.error("BUTLER_FCM_ACCOUNT (ringing the app) needs --data for the phones list")
    return a


class Certificate:
    """An SSL context that picks up a renewed certificate. Each handshake
    gets the newest context that loaded cleanly, so a bad renewal keeps the
    old certificate serving."""

    def __init__(self, cert: Path, key: Path) -> None:
        self.cert, self.key = cert, key
        self.current = self._load()
        self.stamp = self._stamp()
        self.context = self._load()
        self.context.sni_callback = lambda sock, name, ctx: setattr(sock, "context", self.current) or None

    def _load(self) -> ssl.SSLContext:
        ctx = ssl.create_default_context(ssl.Purpose.CLIENT_AUTH)
        ctx.load_cert_chain(self.cert, self.key)
        return ctx

    def _stamp(self) -> tuple:
        return tuple((p.stat().st_mtime_ns, p.stat().st_size) for p in (self.cert, self.key))

    def check(self) -> None:
        try:
            if (stamp := self._stamp()) == self.stamp:
                return
            self.stamp = stamp  # each change is tried once
            self.current = self._load()
            log.info("loaded the renewed TLS certificate")
        except (OSError, ssl.SSLError) as e:
            log.error("the renewed certificate did not load (%s); still serving the old one", e)

    async def watch(self) -> None:
        while True:
            await asyncio.sleep(30)
            self.check()


def make_lock(s: doors.LockSettings | None) -> object | None:
    if not s:
        return None
    from .lock import Lock  # Bluetooth libraries only when a lock is set up

    return Lock(s.proxy_host, s.proxy_key, s.address, s.key, s.slot)


async def start_lock(name: str, lock: object) -> None:
    try:
        await lock.start()
    except Exception as e:  # the doorbell keeps working without the lock
        log.error("%s: Bluetooth proxy failed: %r; unlocking there is unavailable", name, e)


def make_door(a: argparse.Namespace, n: int, d: doors.DoorSettings) -> Calls:
    """Door n's call state, wired to its station and lock."""
    calls = Calls(d.id, d.name, d.buttons)
    calls.door = Door(
        d.station,
        a.local_ip,
        calls,
        sip_port=a.sip_port + SIP_STEP * n,
        audio_port=a.media_port + MEDIA_STEP * n,
        trace=a.trace,
    )
    calls.lock = make_lock(d.lock)
    if calls.lock:
        calls.lock.on_status = calls.lock_changed
    log.info("%s: door station %s, %s", d.name, d.station, "with a lock" if calls.lock else "no lock")
    return calls


async def run(a: argparse.Namespace) -> None:
    # systemd stops services with SIGTERM: end calls and un-register first.
    asyncio.get_running_loop().add_signal_handler(signal.SIGTERM, asyncio.current_task().cancel)
    token = env("BUTLER_WEB_TOKEN")
    shown = "$BUTLER_WEB_TOKEN"  # a token from the environment stays out of the log
    if not token:
        token = shown = secrets.token_hex(16)
        log.info("no BUTLER_WEB_TOKEN set; the link changes on every start")

    sites = [make_door(a, n, d) for n, d in enumerate(a.doors)]
    http = aiohttp.ClientSession()  # for push services
    phones = Phones(a.data, http) if a.data else None
    if not phones:
        log.info("no --data folder; doorbell alerts on phones are off")
    ringer = (
        Ringer(a.data, {"fcm": Fcm.from_env(http, env("BUTLER_FCM_ACCOUNT"))}) if env("BUTLER_FCM_ACCOUNT") else None
    )
    if not ringer:
        log.info("no BUTLER_FCM_ACCOUNT; the Android app won't ring")
    history = History(a.data) if a.data else None
    for c in sites:
        c.history = history
    server = Server(sites, token, phones=phones, ringer=ringer, history=history)
    cert = Certificate(a.tls_cert, a.tls_key) if a.tls_cert else None

    runner = web.AppRunner(server.app, handler_cancellation=False, access_log=None)  # URLs can hold the token
    await runner.setup()
    host, _, port = a.listen.rpartition(":")
    await web.TCPSite(runner, host or None, int(port), ssl_context=cert and cert.context).start()
    scheme = "https" if cert else "http"
    default = {"https": "443", "http": "80"}[scheme]
    link_host = a.host or (host if host not in ("", "0.0.0.0", "::") else a.local_ip)
    log.info(
        "open this link to use butler: %s://%s%s/?t=%s", scheme, link_host, "" if port == default else ":" + port, shown
    )
    if not cert and host not in ("127.0.0.1", "localhost"):
        log.warning("serving plain HTTP on the network: phones won't allow the microphone; use --tls-cert")

    try:
        async with asyncio.TaskGroup() as tg:  # if any part fails, all stop
            for c in sites:
                tg.create_task(c.door.run())
                if c.lock:
                    tg.create_task(start_lock(c.name, c.lock))
                if ringer:
                    tg.create_task(ringer.watch(c))
            if cert:
                tg.create_task(cert.watch())
    finally:
        for c in sites:
            if c.lock:
                await c.lock.stop()
        await runner.cleanup()
        await http.close()


def main() -> None:
    a = parse_args()
    logging.basicConfig(
        level=logging.DEBUG if a.debug or a.trace else logging.INFO,
        format="%(asctime)s %(levelname)s %(name)s: %(message)s",
    )
    if not a.debug:
        for noisy in ("aioice", "aiortc", "aioesphomeapi", "habluetooth", "bleak_esphome"):
            logging.getLogger(noisy).setLevel(logging.WARNING)
    with contextlib.suppress(KeyboardInterrupt, asyncio.CancelledError):
        asyncio.run(run(a))


if __name__ == "__main__":
    main()
