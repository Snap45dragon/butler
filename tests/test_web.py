import asyncio
import json

import pytest
from aiohttp.test_utils import TestClient, TestServer
from test_phones import subscription

from butler.calls import Calls
from butler.phones import Phones
from butler.web import Server

TOKEN = "t" * 32
POST = {"X-Butler": "1"}


class FakeSession:
    def __init__(self, on_talk: object) -> None:
        self.connected, self.done = asyncio.Event(), asyncio.Event()
        self.connected.set()

    async def answer(self, sdp: str) -> str:
        return "v=0 answer"

    def send_audio(self, pkt: bytes) -> None: ...
    def send_video(self, pkt: bytes) -> None: ...

    async def close(self) -> None:
        self.done.set()


class FakeLock:
    def __init__(self, fail: bool = False) -> None:
        self.fail, self.unlocks = fail, 0

    async def unlock(self) -> None:
        if self.fail:
            raise TimeoutError()
        self.unlocks += 1

    def prepare(self) -> None: ...
    def release(self) -> None: ...


class FakeDoor:
    buttons = 4

    def __init__(self) -> None:
        self.hungup: list[str] = []

    async def answer(self, call_id: str) -> None: ...

    async def hangup(self, call_id: str) -> None:
        self.hungup.append(call_id)

    def send_audio(self, frame: bytes) -> None: ...


async def client_for(
    lock: object | None = None, phones: object | None = None, ringer: object | None = None
) -> tuple[TestClient, Calls]:
    calls = Calls()
    calls.door, calls.lock = FakeDoor(), lock
    client = TestClient(TestServer(Server([calls], TOKEN, FakeSession, phones, ringer).app))
    await client.start_server()
    return client, calls


@pytest.fixture
async def signed_in():
    client, calls = await client_for(FakeLock())
    res = await client.get(f"/?t={TOKEN}", allow_redirects=False)
    assert res.status == 303 and res.headers["Location"] == "/"
    assert "HttpOnly" in res.headers["Set-Cookie"] and "SameSite=Lax" in res.headers["Set-Cookie"]
    yield client, calls
    await client.close()


async def connect(client: TestClient) -> dict:
    res = await client.post("/api/connect", json={"offer": {"type": "offer", "sdp": "v=0"}}, headers=POST)
    assert res.status == 200
    return await res.json()


async def test_sign_in() -> None:
    client, _ = await client_for()
    assert (await client.get("/?t=wrong")).status == 401
    assert (await client.get("/")).status == 401
    assert (await client.get("/api/events")).status == 401
    res = await client.get(f"/?t={TOKEN}")  # follows the redirect with the cookie
    assert res.status == 200 and "<title>Door</title>" in await res.text()
    assert "frame-ancestors 'none'" in res.headers["Content-Security-Policy"]
    await client.close()


@pytest.mark.parametrize(
    "path, kind",
    [
        ("/manifest.webmanifest", "application/manifest+json"),
        ("/sw.js", "text/javascript"),
        ("/offline.html", "text/html"),
        ("/icon-192.png", "image/png"),
        ("/icon-512.png", "image/png"),
        ("/badge-96.png", "image/png"),
        ("/app.js", "text/javascript"),
    ],
)
async def test_app_files_need_no_sign_in(path: str, kind: str) -> None:
    client, _ = await client_for()
    res = await client.get(path)
    assert res.status == 200 and res.content_type == kind
    await client.close()


async def test_manifest_icons_exist() -> None:
    client, _ = await client_for()
    manifest = await (await client.get("/manifest.webmanifest")).json(content_type=None)
    assert manifest["display"] == "standalone" and manifest["start_url"] == "/"
    for icon in manifest["icons"]:
        assert (await client.get(icon["src"])).status == 200
    await client.close()


async def test_visits_renew_the_cookie(signed_in) -> None:
    client, _ = signed_in
    res = await client.get("/")
    assert res.status == 200 and f"Max-Age={400 * 24 * 3600}" in res.headers["Set-Cookie"]


async def test_posts_need_the_header(signed_in) -> None:
    client, _ = signed_in
    assert (await client.post("/api/connect", json={})).status == 403


@pytest.mark.parametrize("auth, status", [(f"Bearer {TOKEN}", 200), ("Bearer wrong", 401), (f"Basic {TOKEN}", 401)])
async def test_apps_use_a_bearer_token(auth: str, status: int) -> None:
    client, _ = await client_for()
    offer = {"offer": {"type": "offer", "sdp": "v=0"}}
    assert (await client.post("/api/connect", json=offer, headers={"Authorization": auth})).status == status
    await client.close()


async def test_answer_and_unlock(signed_in) -> None:
    client, calls = signed_in
    page = await connect(client)
    assert page["answer"] == {"type": "answer", "sdp": "v=0 answer"} and page["unlock"] is True

    assert (await client.post("/api/answer", json={"clientId": page["clientId"]}, headers=POST)).status == 409
    calls.door_ringing("c1", 1)
    assert (await client.post("/api/answer", json={"clientId": page["clientId"]}, headers=POST)).status == 204
    assert calls.state["answeredBy"] == page["handle"]
    assert (await client.post("/api/answer", json={"clientId": "nope"}, headers=POST)).status == 404

    assert (await client.post("/api/unlock", json={"clientId": page["clientId"]}, headers=POST)).status == 204
    assert (await client.post("/api/unlock", json={"clientId": "nope"}, headers=POST)).status == 404


async def test_events_stream_the_state(signed_in) -> None:
    client, calls = signed_in
    res = await client.get("/api/events")
    first = json.loads((await res.content.readline()).decode()[len("data: ") :])
    assert first["status"] == "idle"
    await res.content.readline()
    calls.door_ringing("c1", 3)
    ringing = json.loads((await res.content.readline()).decode()[len("data: ") :])
    assert (ringing["status"], ringing["button"]) == ("ringing", 3)
    res.close()


@pytest.mark.parametrize("lock, status", [(None, 404), (FakeLock(fail=True), 502)])
async def test_unlock_failures(lock: object, status: int) -> None:
    client, _ = await client_for(lock)
    await client.get(f"/?t={TOKEN}")
    page = await connect(client)
    assert page["unlock"] is (lock is not None)
    assert (await client.post("/api/unlock", json={"clientId": page["clientId"]}, headers=POST)).status == status
    await client.close()


def test_short_token_is_refused() -> None:
    with pytest.raises(ValueError):
        Server([Calls()], "short")


async def test_push_needs_a_data_folder(signed_in) -> None:
    client, _ = signed_in
    assert (await client.get("/api/push/key")).status == 404


async def test_turning_alerts_on_and_testing(tmp_path) -> None:
    phones, sent = Phones(tmp_path), []

    async def send(message: dict, only: str | None = None, **options: object) -> dict:
        sent.append((message, only, options))
        return {only: 201}

    phones.send = send
    client, _ = await client_for(phones=phones)
    await client.get(f"/?t={TOKEN}")
    assert (await (await client.get("/api/push/key")).json())["key"] == phones.vapid.public_key

    sub = subscription()
    test = {"endpoint": sub["endpoint"]}
    assert (await client.post("/api/push/test", json=test, headers=POST)).status == 404
    bad = await client.post("/api/push/subscribe", json={"subscription": sub, "name": ""}, headers=POST)
    assert bad.status == 400
    ok = await client.post("/api/push/subscribe", json={"subscription": sub, "name": "Alex"}, headers=POST)
    assert ok.status == 204 and phones.phones[0]["name"] == "Alex"
    assert (await client.post("/api/push/test", json=test, headers=POST)).status == 204
    assert sent[0][1] == sub["endpoint"] and sent[0][2]["urgency"] == "high"
    assert sent[0][0]["renotify"] is True  # sounds again even if the last test alert is still showing
    assert (await client.post("/api/push/unsubscribe", json=test, headers=POST)).status == 204
    assert phones.phones == []
    await client.close()


async def test_ringing_needs_setting_up(signed_in) -> None:
    client, _ = signed_in
    phone = {"type": "fcm", "token": "t1", "name": "Alex"}
    assert (await client.post("/api/phones", json=phone, headers=POST)).status == 404


async def test_registering_phones_and_answering_by_name(tmp_path) -> None:
    from test_ringer import FakeSender

    from butler.ringer import Ringer

    ringer = Ringer(tmp_path, {"fcm": FakeSender()})
    client, calls = await client_for(ringer=ringer)
    bearer = {"Authorization": f"Bearer {TOKEN}"}
    phone = {"type": "fcm", "token": "t1", "name": "Alex"}
    assert (await client.post("/api/phones", json={**phone, "type": "apns"}, headers=bearer)).status == 400
    assert (await client.post("/api/phones", json=phone, headers=bearer)).status == 204
    assert [p["name"] for p in ringer.phones] == ["Alex"]

    offer = {"type": "offer", "sdp": "v=0"}
    assert (await client.post("/api/connect", json={"offer": offer, "name": 5}, headers=bearer)).status == 400
    page = await (await client.post("/api/connect", json={"offer": offer, "name": "Alex"}, headers=bearer)).json()
    calls.door_ringing("c1", 1)
    assert (await client.post("/api/answer", json={"clientId": page["clientId"]}, headers=bearer)).status == 204
    assert calls.state["answeredName"] == "Alex"

    assert (await client.request("DELETE", "/api/phones", json={"token": "t1"}, headers=bearer)).status == 204
    assert ringer.phones == []
    await client.close()


async def test_unlocks_are_in_the_history(tmp_path) -> None:
    from butler.history import History

    history = History(tmp_path)
    calls = Calls("2", "Basement")
    calls.lock = FakeLock()
    client = TestClient(TestServer(Server([calls], TOKEN, FakeSession, history=history).app))
    await client.start_server()
    bearer = {"Authorization": f"Bearer {TOKEN}"}
    assert (await (await client.get("/api/history", headers=bearer)).json()) == {"events": []}
    offer = {"type": "offer", "sdp": "v=0"}
    page = await (await client.post("/api/connect", json={"offer": offer, "name": "Alex"}, headers=bearer)).json()
    assert (await client.post("/api/unlock", json={"clientId": page["clientId"]}, headers=bearer)).status == 204
    events = (await (await client.get("/api/history", headers=bearer)).json())["events"]
    assert [(e["type"], e["door"], e["by"], e["ok"]) for e in events] == [("unlock", "Basement", "Alex", True)]
    await client.close()


async def two_doors() -> tuple[TestClient, Calls, Calls]:
    floors = ("Ground floor", "First floor", "Second floor", "Third floor")
    ground, basement = Calls("1", "Ground floor", floors), Calls("2", "Basement", floors)
    ground.door, basement.door = FakeDoor(), FakeDoor()
    ground.lock, basement.lock = FakeLock(), FakeLock()
    client = TestClient(TestServer(Server([ground, basement], TOKEN, FakeSession).app))
    await client.start_server()
    return client, ground, basement


BEARER = {"Authorization": f"Bearer {TOKEN}"}
FLOORS = ["Ground floor", "First floor", "Second floor", "Third floor"]


async def test_the_app_names_the_door() -> None:
    client, ground, basement = await two_doors()
    await client.get(f"/?t={TOKEN}")
    page = await connect(client)
    assert page["doors"] == [
        {"id": "1", "name": "Ground floor", "unlock": True, "buttons": 4, "buttonNames": FLOORS},
        {"id": "2", "name": "Basement", "unlock": True, "buttons": 4, "buttonNames": FLOORS},
    ]
    me = {"clientId": page["clientId"]}
    basement.door_ringing("c1", 1)
    assert (await client.post("/api/answer", json=me, headers=POST)).status == 409  # no door: the first, idle
    assert (await client.post("/api/answer", json={**me, "door": "9"}, headers=POST)).status == 404
    assert (await client.post("/api/answer", json={**me, "door": "2"}, headers=POST)).status == 204
    assert basement.holder == page["handle"] and ground.holder == ""

    # One call at a time: the media goes to one door.
    ground.door_ringing("c2", 3)
    assert (await client.post("/api/answer", json={**me, "door": "1"}, headers=POST)).status == 409

    assert (await client.post("/api/unlock", json={**me, "door": "2"}, headers=POST)).status == 204
    assert (basement.lock.unlocks, ground.lock.unlocks) == (1, 0)
    assert (await client.post("/api/hangup", json=me, headers=POST)).status == 204  # the call it holds
    assert basement.door.hungup == ["c1"]
    await client.close()


async def test_the_app_streams_every_door_and_the_page_the_first() -> None:
    client, _, basement = await two_doors()

    async def state(res: object) -> dict:
        line = (await res.content.readline()).decode()
        await res.content.readline()
        return json.loads(line[len("data: ") :])

    app = await client.get("/api/events?doors=all", headers=BEARER)
    page = await client.get("/api/events", headers=BEARER)
    assert {(await state(app))["door"] for _ in range(2)} == {"1", "2"}
    assert (await state(page))["doorName"] == "Ground floor"
    basement.door_ringing("c1", 2)
    ringing = await state(app)
    assert (ringing["door"], ringing["doorName"], ringing["status"]) == ("2", "Basement", "ringing")
    app.close()
    page.close()
    await client.close()
