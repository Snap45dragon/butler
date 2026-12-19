"""Web Push: message encryption (RFC 8291) and VAPID signing (RFC 8292), on
cryptography, sent with aiohttp (RFC 8030). No Firebase project: Chrome's
push service relays the message to the phone."""

import base64
import json
import os
import time
from urllib.parse import urlsplit

import aiohttp
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.hazmat.primitives.asymmetric.utils import decode_dss_signature
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives.kdf.hkdf import HKDF

RECORD_SIZE = 4096
MAX_PAYLOAD = RECORD_SIZE - 86 - 16 - 1  # header, GCM tag and the padding delimiter
SUBJECT = "mailto:butler@localhost.invalid"  # VAPID asks for a contact; nothing here needs one


def b64(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def unb64(text: str) -> bytes:
    return base64.urlsafe_b64decode(text + "=" * (-len(text) % 4))


def point(key: ec.EllipticCurvePublicKey) -> bytes:
    return key.public_bytes(serialization.Encoding.X962, serialization.PublicFormat.UncompressedPoint)


def _hkdf(salt: bytes, ikm: bytes, info: bytes, length: int) -> bytes:
    return HKDF(hashes.SHA256(), length, salt, info).derive(ikm)


def encrypt(
    plaintext: bytes,
    ua_public: bytes,
    auth: bytes,
    as_private: ec.EllipticCurvePrivateKey | None = None,
    salt: bytes | None = None,
) -> bytes:
    """One aes128gcm record for the phone's key (p256dh) and auth secret. A fresh
    key and salt each time; tests pass them in to check RFC 8291's example."""
    if len(plaintext) > MAX_PAYLOAD:
        raise ValueError(f"push payload is {len(plaintext)} bytes; the limit is {MAX_PAYLOAD}")
    as_private = as_private or ec.generate_private_key(ec.SECP256R1())
    salt = salt or os.urandom(16)
    as_public = point(as_private.public_key())
    secret = as_private.exchange(ec.ECDH(), ec.EllipticCurvePublicKey.from_encoded_point(ec.SECP256R1(), ua_public))
    ikm = _hkdf(auth, secret, b"WebPush: info\0" + ua_public + as_public, 32)
    cek = _hkdf(salt, ikm, b"Content-Encoding: aes128gcm\0", 16)
    nonce = _hkdf(salt, ikm, b"Content-Encoding: nonce\0", 12)
    header = salt + RECORD_SIZE.to_bytes(4, "big") + bytes([len(as_public)]) + as_public
    return header + AESGCM(cek).encrypt(nonce, plaintext + b"\x02", None)


class Vapid:
    """butler's identity towards push services: an ES256 key whose public half
    the page hands to the browser when it subscribes."""

    def __init__(self, key: ec.EllipticCurvePrivateKey) -> None:
        self.key = key
        self.public_key = b64(point(key.public_key()))

    def authorization(self, endpoint: str, now: float | None = None) -> str:
        url = urlsplit(endpoint)
        claims = {"aud": f"{url.scheme}://{url.netloc}", "exp": int(now or time.time()) + 12 * 3600, "sub": SUBJECT}
        signing_input = ".".join(
            b64(json.dumps(part, separators=(",", ":")).encode()) for part in ({"typ": "JWT", "alg": "ES256"}, claims)
        )
        r, s = decode_dss_signature(self.key.sign(signing_input.encode(), ec.ECDSA(hashes.SHA256())))
        jwt = f"{signing_input}.{b64(r.to_bytes(32, 'big') + s.to_bytes(32, 'big'))}"  # raw r||s, not DER
        return f"vapid t={jwt}, k={self.public_key}"


async def send(
    http: aiohttp.ClientSession,
    vapid: Vapid,
    subscription: dict,
    message: dict,
    urgency: str = "normal",
    ttl: int = 60,
    topic: str | None = None,
) -> int:
    """Sends one message; returns the push service's status (201 means accepted)."""
    keys = subscription["keys"]
    body = encrypt(json.dumps(message).encode(), unb64(keys["p256dh"]), unb64(keys["auth"]))
    headers = {
        "Authorization": vapid.authorization(subscription["endpoint"]),
        "Content-Encoding": "aes128gcm",
        "Content-Type": "application/octet-stream",
        "TTL": str(ttl),
        "Urgency": urgency,
    }
    if topic:
        headers["Topic"] = topic  # a newer message with the same topic replaces an undelivered one
    async with http.post(
        subscription["endpoint"], data=body, headers=headers, timeout=aiohttp.ClientTimeout(total=5)
    ) as res:
        return res.status
