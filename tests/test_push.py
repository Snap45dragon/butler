import json

import pytest
from aiohttp import ClientSession, web
from aiohttp.test_utils import TestServer
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.hazmat.primitives.asymmetric.utils import encode_dss_signature
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives.kdf.hkdf import HKDF

from butler.push import MAX_PAYLOAD, Vapid, b64, encrypt, point, send, unb64


def private(text: str) -> ec.EllipticCurvePrivateKey:
    return ec.derive_private_key(int.from_bytes(unb64(text), "big"), ec.SECP256R1())


def test_rfc8291_example() -> None:
    """The worked example in RFC 8291 section 5 and Appendix A, byte for byte."""
    result = encrypt(
        unb64("V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24"),
        unb64("BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"),
        unb64("BTBZMqHH6r4Tts7J_aSIgg"),
        as_private=private("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"),
        salt=unb64("DGv6ra1nlYgDCS1FRnbzlw"),
    )
    header = unb64(
        "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml"
        "mlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
    )
    ciphertext = unb64("8pfeW0KbunFT06SuDKoJH9Ql87S1QUrdirN6GcG7sFz1y1sqLgVi1VhjVkHsUoEsbI_0LpXMuGvnzQ")
    assert result == header + ciphertext


def decrypt(record: bytes, ua: ec.EllipticCurvePrivateKey, auth: bytes) -> bytes:
    """What the phone does, to check fresh-key messages round-trip."""
    salt, as_public, ciphertext = record[:16], record[21:86], record[86:]
    secret = ua.exchange(ec.ECDH(), ec.EllipticCurvePublicKey.from_encoded_point(ec.SECP256R1(), as_public))
    ikm = HKDF(hashes.SHA256(), 32, auth, b"WebPush: info\0" + point(ua.public_key()) + as_public).derive(secret)
    cek = HKDF(hashes.SHA256(), 16, salt, b"Content-Encoding: aes128gcm\0").derive(ikm)
    nonce = HKDF(hashes.SHA256(), 12, salt, b"Content-Encoding: nonce\0").derive(ikm)
    return AESGCM(cek).decrypt(nonce, ciphertext, None).rstrip(b"\x02")


def test_each_message_has_a_fresh_key() -> None:
    ua, auth = ec.generate_private_key(ec.SECP256R1()), b"a" * 16
    first, second = (encrypt(b"hello", point(ua.public_key()), auth) for _ in range(2))
    assert first != second and decrypt(first, ua, auth) == decrypt(second, ua, auth) == b"hello"


def test_payload_limit() -> None:
    ua = point(ec.generate_private_key(ec.SECP256R1()).public_key())
    encrypt(b"x" * MAX_PAYLOAD, ua, b"a" * 16)
    with pytest.raises(ValueError):
        encrypt(b"x" * (MAX_PAYLOAD + 1), ua, b"a" * 16)


def test_vapid_token() -> None:
    key = ec.generate_private_key(ec.SECP256R1())
    vapid = Vapid(key)
    header = vapid.authorization("https://fcm.googleapis.com/fcm/send/abc", now=1000)
    token, k = header.removeprefix("vapid t=").split(", k=")
    assert k == vapid.public_key and unb64(k) == point(key.public_key())
    head, claims, sig = token.split(".")
    assert json.loads(unb64(head)) == {"typ": "JWT", "alg": "ES256"}
    assert json.loads(unb64(claims))["aud"] == "https://fcm.googleapis.com"
    assert json.loads(unb64(claims))["exp"] == 1000 + 12 * 3600
    raw = unb64(sig)
    assert len(raw) == 64
    der = encode_dss_signature(int.from_bytes(raw[:32], "big"), int.from_bytes(raw[32:], "big"))
    key.public_key().verify(der, f"{head}.{claims}".encode(), ec.ECDSA(hashes.SHA256()))


async def test_send_to_a_fake_push_service() -> None:
    ua, auth = ec.generate_private_key(ec.SECP256R1()), b"s" * 16
    got = {}

    async def receive(request: web.Request) -> web.Response:
        got.update(headers=request.headers, body=await request.read())
        return web.Response(status=201)

    app = web.Application()
    app.router.add_post("/push/abc", receive)
    async with TestServer(app) as server, ClientSession() as http:
        sub = {
            "endpoint": str(server.make_url("/push/abc")),
            "keys": {"p256dh": b64(point(ua.public_key())), "auth": b64(auth)},
        }
        vapid = Vapid(ec.generate_private_key(ec.SECP256R1()))
        status = await send(http, vapid, sub, {"title": "hi"}, "high", 30, "door")
    assert status == 201
    assert got["headers"]["Urgency"] == "high" and got["headers"]["TTL"] == "30" and got["headers"]["Topic"] == "door"
    assert got["headers"]["Content-Encoding"] == "aes128gcm"
    assert json.loads(decrypt(got["body"], ua, auth)) == {"title": "hi"}
