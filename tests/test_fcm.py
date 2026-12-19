import base64
import json

import pytest
from aiohttp import ClientSession, web
from aiohttp.test_utils import TestServer
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import padding, rsa

from butler.fcm import Fcm, Refused

KEY = rsa.generate_private_key(public_exponent=65537, key_size=2048)


def account(token_uri: str = "https://oauth2.example/token") -> dict:
    pem = KEY.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8, serialization.NoEncryption())
    return {"project_id": "p1", "client_email": "b@p1.iam.example", "token_uri": token_uri, "private_key": pem.decode()}


def unb64(text: str) -> bytes:
    return base64.urlsafe_b64decode(text + "=" * (-len(text) % 4))


def test_the_assertion_is_signed_by_the_account_key() -> None:
    jwt = Fcm(None, account()).assertion(1000)
    header, claims, signature = jwt.split(".")
    KEY.public_key().verify(unb64(signature), f"{header}.{claims}".encode(), padding.PKCS1v15(), hashes.SHA256())
    claims = json.loads(unb64(claims))
    assert claims["iss"] == "b@p1.iam.example" and claims["exp"] - claims["iat"] == 3600
    assert claims["scope"] == "https://www.googleapis.com/auth/firebase.messaging"


@pytest.mark.parametrize("bad", [{}, {**account(), "private_key": "nope"}])
def test_bad_account_files(bad: dict) -> None:
    with pytest.raises(ValueError):
        Fcm(None, bad)


def test_the_account_comes_base64_encoded() -> None:
    assert Fcm.from_env(None, base64.b64encode(json.dumps(account()).encode()).decode()).project == "p1"
    with pytest.raises(ValueError):
        Fcm.from_env(None, json.dumps(account()))


async def test_sending() -> None:
    seen = {"tokens": 0, "sent": []}

    async def token(request: web.Request) -> web.Response:
        assert (await request.post())["grant_type"] == "urn:ietf:params:oauth:grant-type:jwt-bearer"
        seen["tokens"] += 1
        return web.json_response({"access_token": "a1", "expires_in": 3600})

    async def send(request: web.Request) -> web.Response:
        assert request.headers["Authorization"] == "Bearer a1"
        message = (await request.json())["message"]
        seen["sent"].append(message)
        return web.Response(status={"gone": 404, "bad": 500}.get(message["token"], 200), text="{}")

    app = web.Application()
    app.add_routes([web.post("/token", token), web.post("/send", send)])
    async with TestServer(app) as server, ClientSession() as http:
        fcm = Fcm(http, account(str(server.make_url("/token"))))
        fcm.url = str(server.make_url("/send"))
        assert await fcm.send("phone", {"type": "ring"}, 60) is True
        assert await fcm.send("gone", {"type": "ring"}, 60) is False
        with pytest.raises(Refused):
            await fcm.send("bad", {"type": "ring"}, 60)
    assert seen["tokens"] == 1  # the access token is reused
    android = {"priority": "high", "ttl": "60s"}
    assert seen["sent"][0] == {"token": "phone", "data": {"type": "ring"}, "android": android}
