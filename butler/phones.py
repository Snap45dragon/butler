"""The phones that get doorbell alerts: their push subscriptions and butler's
VAPID key, kept in the data folder, and sending to all of them at once.

Subscription endpoints are secret URLs (anyone holding one can push to that
phone), so the files are 0600 and logs show only a short hash."""

import asyncio
import hashlib
import json
import logging
import os
import time
from pathlib import Path
from urllib.parse import urlsplit

import aiohttp
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import ec

from . import push

log = logging.getLogger("butler.phones")
MAX_PHONES = 20


def short(endpoint: str) -> str:
    return hashlib.sha256(endpoint.encode()).hexdigest()[:8]


def _write(path: Path, data: bytes) -> None:
    """Atomic, and never readable by others."""
    tmp = path.with_suffix(".tmp")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "wb") as f:
        f.write(data)
    os.replace(tmp, path)


def check(subscription: object, name: object) -> tuple[dict, str]:
    """Validates what a page sends: butler will POST to the endpoint, so it must
    be an https URL, and the keys must be a P-256 point and a 16-byte secret."""
    if not isinstance(subscription, dict) or not isinstance(name, str) or not 0 < len(name.strip()) <= 40:
        raise ValueError("expected a subscription and a name of up to 40 characters")
    endpoint, keys = subscription.get("endpoint"), subscription.get("keys") or {}
    if not isinstance(endpoint, str) or len(endpoint) > 1024 or urlsplit(endpoint).scheme != "https":
        raise ValueError("the push endpoint must be an https URL")
    try:
        p256dh, auth = push.unb64(keys["p256dh"]), push.unb64(keys["auth"])
        ec.EllipticCurvePublicKey.from_encoded_point(ec.SECP256R1(), p256dh)
    except (KeyError, TypeError, ValueError) as e:
        raise ValueError("bad subscription keys") from e
    if len(auth) != 16:
        raise ValueError("bad subscription keys")
    return {"endpoint": endpoint, "keys": {"p256dh": keys["p256dh"], "auth": keys["auth"]}}, name.strip()


class Phones:
    def __init__(self, data: Path, http: aiohttp.ClientSession | None = None) -> None:
        data.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.file, self.http = data / "phones.json", http
        self.vapid = push.Vapid(self._key(data / "vapid.pem"))
        self.phones: list[dict] = json.loads(self.file.read_text()) if self.file.exists() else []

    @staticmethod
    def _key(path: Path) -> ec.EllipticCurvePrivateKey:
        if path.exists():
            return serialization.load_pem_private_key(path.read_bytes(), None)
        key = ec.generate_private_key(ec.SECP256R1())
        pkcs8 = serialization.PrivateFormat.PKCS8
        _write(path, key.private_bytes(serialization.Encoding.PEM, pkcs8, serialization.NoEncryption()))
        log.info("made a new VAPID key; phones must turn alerts on again")
        return key

    def _save(self) -> None:
        _write(self.file, json.dumps(self.phones, indent=1).encode())

    def add(self, subscription: object, name: object) -> None:
        sub, name = check(subscription, name)
        others = [p for p in self.phones if p["subscription"]["endpoint"] != sub["endpoint"]]
        if len(others) >= MAX_PHONES:
            raise ValueError(f"at most {MAX_PHONES} phones; remove one first")
        old = next((p for p in self.phones if p["subscription"]["endpoint"] == sub["endpoint"]), {})
        self.phones = [*others, {"subscription": sub, "name": name, "added": old.get("added", int(time.time()))}]
        self._save()
        if not old or old["name"] != name:
            log.info("alerts on for %s (%s)", name, short(sub["endpoint"]))

    def remove(self, endpoint: str) -> None:
        kept = [p for p in self.phones if p["subscription"]["endpoint"] != endpoint]
        if len(kept) != len(self.phones):
            self.phones = kept
            self._save()
            log.info("alerts off for %s", short(endpoint))

    async def send(self, message: dict, only: str | None = None, **options: object) -> dict[str, int]:
        """Sends to every phone (or just the endpoint `only`) in parallel; returns
        status by endpoint. Phones the push service has forgotten are removed."""
        targets = [p for p in self.phones if only in (None, p["subscription"]["endpoint"])]
        results = await asyncio.gather(*(self._send_one(p, message, options) for p in targets))
        return {p["subscription"]["endpoint"]: status for p, status in zip(targets, results, strict=True)}

    async def _send_one(self, phone: dict, message: dict, options: dict) -> int:
        endpoint = phone["subscription"]["endpoint"]
        try:
            status = await push.send(self.http, self.vapid, phone["subscription"], message, **options)
        except (aiohttp.ClientError, TimeoutError) as e:
            log.warning("push to %s (%s) failed: %r", phone["name"], short(endpoint), e)
            return 0
        if status in (404, 410):  # unsubscribed, app uninstalled, or expired
            self.remove(endpoint)
        elif status >= 300:
            log.warning("push to %s (%s) refused: HTTP %d", phone["name"], short(endpoint), status)
        return status
