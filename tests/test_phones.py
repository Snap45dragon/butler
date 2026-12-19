import json
import stat

import pytest
from aiohttp import ClientSession, web
from aiohttp.test_utils import TestServer
from cryptography.hazmat.primitives.asymmetric import ec

from butler.phones import MAX_PHONES, Phones
from butler.push import b64, point


def subscription(endpoint: str = "https://fcm.googleapis.com/fcm/send/abc") -> dict:
    ua = ec.generate_private_key(ec.SECP256R1())
    return {"endpoint": endpoint, "keys": {"p256dh": b64(point(ua.public_key())), "auth": b64(b"a" * 16)}}


def test_key_and_phones_persist_privately(tmp_path) -> None:
    data = tmp_path / "data"
    phones = Phones(data)
    phones.add(subscription(), " Alex's phone ")
    again = Phones(data)
    assert again.vapid.public_key == phones.vapid.public_key
    assert [p["name"] for p in again.phones] == ["Alex's phone"]
    assert stat.S_IMODE(data.stat().st_mode) == 0o700
    for f in ("vapid.pem", "phones.json"):
        assert stat.S_IMODE((data / f).stat().st_mode) == 0o600


def test_adding_again_renames_and_remove(tmp_path) -> None:
    phones, sub = Phones(tmp_path), subscription()
    phones.add(sub, "Alex")
    phones.add(sub, "Sam")
    assert [p["name"] for p in phones.phones] == ["Sam"]
    phones.remove(sub["endpoint"])
    assert phones.phones == [] and json.loads((tmp_path / "phones.json").read_text()) == []


@pytest.mark.parametrize(
    "sub, name",
    [
        (subscription("http://fcm.googleapis.com/x"), "Alex"),
        (subscription("file:///etc/passwd"), "Alex"),
        ({"endpoint": "https://x.example/1", "keys": {"p256dh": "AAAA", "auth": b64(b"a" * 16)}}, "Alex"),
        ({**subscription(), "keys": {**subscription()["keys"], "auth": b64(b"short")}}, "Alex"),
        (subscription(), ""),
        (subscription(), "x" * 41),
        ("nope", "Alex"),
    ],
)
def test_bad_subscriptions_are_refused(tmp_path, sub: object, name: object) -> None:
    with pytest.raises(ValueError):
        Phones(tmp_path).add(sub, name)


def test_phone_limit(tmp_path) -> None:
    phones = Phones(tmp_path)
    for i in range(MAX_PHONES):
        phones.add(subscription(f"https://fcm.googleapis.com/fcm/send/{i}"), "p")
    with pytest.raises(ValueError):
        phones.add(subscription("https://fcm.googleapis.com/fcm/send/new"), "p")


async def test_send_drops_forgotten_phones(tmp_path) -> None:
    async def receive(request: web.Request) -> web.Response:
        return web.Response(status=int(request.match_info["status"]))

    app = web.Application()
    app.router.add_post("/{status}", receive)
    async with TestServer(app) as server, ClientSession() as http:
        phones = Phones(tmp_path, http)
        url = lambda status: str(server.make_url(f"/{status}"))  # noqa: E731
        # Added directly: the test push service is plain http, which add() refuses.
        phones.phones = [{"subscription": subscription(url(s)), "name": str(s)} for s in (201, 410, 429)]
        results = await phones.send({"title": "hi"})
        assert results == {url(201): 201, url(410): 410, url(429): 429}
        assert [p["name"] for p in phones.phones] == ["201", "429"]
        assert await phones.send({"title": "hi"}, only=url(429)) == {url(429): 429}
