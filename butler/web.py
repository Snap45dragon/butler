"""The apps' API (docs/app-protocol.md): live call state as Server-Sent Events, the
WebRTC connection, answer, hang up, unlock, history, and the phones that ring.

Several doors share one server: requests name the door by id ("door"); a request
without one is for the first door."""

import asyncio
import hmac
import json
import logging
import secrets
from collections.abc import Callable

from aiohttp import web

from . import calls
from .bridge import Session

log = logging.getLogger("butler.web")
# Seconds between check-ins on a quiet event stream. The phone's reply tells a wired mesh
# which access point it is on after a Wi-Fi handover; the app gives up after 20 s of silence.
KEEPALIVE = 10
MAX_CLIENTS = 8  # open app connections
CSP = "default-src 'none'; frame-ancestors 'none'"  # JSON only: nothing to load or frame


@web.middleware
async def security_headers(request: web.Request, handler: Callable) -> web.StreamResponse:
    res = await handler(request)
    res.headers.update(
        {
            "Content-Security-Policy": CSP,
            "Referrer-Policy": "no-referrer",
            "X-Content-Type-Options": "nosniff",
            "Cache-Control": "no-store",
        }
    )
    return res


class Server:
    def __init__(
        self,
        doors: list[calls.Calls],
        token: str,
        new_session: Callable[[Callable], Session] = Session,
        ringer: object | None = None,
        history: object | None = None,
    ) -> None:
        if len(token) < 16:
            raise ValueError("the web token must be at least 16 characters")
        if not doors:
            raise ValueError("at least one door")
        self.doors, self.token, self.new_session = {d.id: d for d in doors}, token, new_session
        self.calls = doors[0]  # the first door: requests that name none
        self.ringer, self.history = ringer, history
        self.clients: dict[str, tuple[str, Session]] = {}  # secret client id -> (public handle, session)
        self.names: dict[str, str] = {}  # handle -> the phone's name, if it gave one
        self.pending = 0
        self.watchers: set[asyncio.Task] = set()
        self.app = web.Application(middlewares=[security_headers])
        self.app.add_routes(
            [
                web.get("/api/events", self.authed(self.events)),
                web.post("/api/connect", self.authed(self.connect)),
                web.post("/api/answer", self.authed(self.answer)),
                web.post("/api/hangup", self.authed(self.hangup)),
                web.post("/api/unlock", self.authed(self.unlock)),
                web.get("/api/history", self.authed(self.recent)),
                web.get("/api/picture", self.authed(self.photo)),
                web.post("/api/phones", self.authed(self.phone_add)),
                web.delete("/api/phones", self.authed(self.phone_remove)),
            ]
        )

    def _valid(self, t: str | None) -> bool:
        return bool(t) and hmac.compare_digest(t.encode(), self.token.encode())

    def authed(self, handler: Callable) -> Callable:
        """Requires the app's `Authorization: Bearer <token>`. A browser never sends
        that header on its own, so there is no request forgery to guard against."""

        async def wrapped(request: web.Request) -> web.StreamResponse:
            scheme, _, bearer = request.headers.get("Authorization", "").partition(" ")
            if scheme.lower() != "bearer" or not self._valid(bearer):
                raise web.HTTPUnauthorized(text="not paired")
            return await handler(request)

        return wrapped

    async def events(self, request: web.Request) -> web.StreamResponse:
        res = web.StreamResponse(headers={"Content-Type": "text/event-stream"})
        await res.prepare(request)
        queues = {d.subscribe(): d for d in self.doors.values()}  # every door's states
        gets = {asyncio.ensure_future(q.get()): q for q in queues}
        try:
            while True:
                done, _ = await asyncio.wait(gets, timeout=KEEPALIVE, return_when=asyncio.FIRST_COMPLETED)
                if not done:
                    await res.write(b": keep-alive\n\n")  # keeps idle connections and proxies open
                for task in done:
                    q = gets.pop(task)
                    await res.write(f"data: {json.dumps(task.result())}\n\n".encode())
                    gets[asyncio.ensure_future(q.get())] = q
        except (ConnectionResetError, asyncio.CancelledError):
            return res
        finally:
            for task in gets:
                task.cancel()
            for q, d in queues.items():
                d.unsubscribe(q)

    async def _json(self, request: web.Request) -> dict:
        try:
            body = await request.json()
        except ValueError as e:
            raise web.HTTPBadRequest(text="bad JSON") from e
        if not isinstance(body, dict):
            raise web.HTTPBadRequest(text="bad JSON")
        return body

    async def connect(self, request: web.Request) -> web.StreamResponse:
        """Answers an app's WebRTC offer while nothing rings, so answering is instant."""
        body = await self._json(request)
        offer, name = body.get("offer") or {}, body.get("name", "")
        if offer.get("type") != "offer" or not isinstance(offer.get("sdp"), str):
            raise web.HTTPBadRequest(text="expected an SDP offer")
        if not isinstance(name, str) or len(name) > 40:
            raise web.HTTPBadRequest(text="name: up to 40 characters")
        if len(self.clients) + self.pending >= MAX_CLIENTS:
            raise web.HTTPServiceUnavailable(text="too many phones connected; close the app on one")
        client_id, handle = secrets.token_hex(16), secrets.token_hex(6)  # the handle is public
        self.pending += 1
        try:
            sess = self.new_session(lambda frame: self._talk(handle, frame))
            try:
                sdp = await asyncio.wait_for(sess.answer(offer["sdp"]), 10)
            except Exception as e:
                await sess.close()
                log.warning("app offer failed: %s", e)
                raise web.HTTPBadRequest(text="could not answer the offer") from e
        finally:
            self.pending -= 1
        self.clients[client_id] = (handle, sess)
        if name.strip():
            self.names[handle] = name.strip()
        task = asyncio.create_task(self._watch(client_id, handle, sess))
        self.watchers.add(task)  # held so it isn't garbage collected mid-call
        task.add_done_callback(self.watchers.discard)
        log.info("app %s connected from %s", handle, request.remote)
        return web.json_response(
            {
                "clientId": client_id,
                "handle": handle,
                "unlock": self.calls.lock is not None,  # door "1"'s; apps before 0.3.0 need it
                "doors": [
                    {
                        "id": d.id,
                        "name": d.name,
                        "unlock": d.lock is not None,
                        "buttons": (n := d.door.buttons if d.door else 0),
                        "buttonNames": [d.button_name(b) for b in range(1, n + 1)],  # e.g. "First floor"
                    }
                    for d in self.doors.values()
                ],
                "answer": {"type": "answer", "sdp": sdp},
            }
        )

    async def _watch(self, client_id: str, handle: str, sess: Session) -> None:
        """Forgets an app when its connection ends; closes one that never connects."""
        try:
            await asyncio.wait_for(sess.connected.wait(), 30)
            await sess.done.wait()
        except TimeoutError:
            log.warning("app %s never connected", handle)
        await sess.close()
        self.clients.pop(client_id, None)
        self.names.pop(handle, None)
        for d in self.doors.values():
            await d.peer_gone(handle)
        log.info("app %s disconnected", handle)

    def _talk(self, handle: str, frame: bytes) -> None:
        for d in self.doors.values():
            d.talk(handle, frame)  # only the door this app holds takes it

    def _held(self, handle: str) -> calls.Calls | None:
        return next((d for d in self.doors.values() if d.state["status"] == "answered" and d.holder == handle), None)

    async def _client(self, request: web.Request) -> tuple[str, Session, calls.Calls | None]:
        """The app's handle and session, and the door it names (None if it names none)."""
        body = await self._json(request)
        if not (p := self.clients.get(body.get("clientId"))):
            raise web.HTTPNotFound(text="unknown client; connect again")
        if "door" not in body:
            return *p, None
        if not (door := self.doors.get(body["door"])):
            raise web.HTTPNotFound(text="unknown door")
        return *p, door

    async def answer(self, request: web.Request) -> web.StreamResponse:
        handle, sess, door = await self._client(request)
        door = door or self.calls
        # Answering for an app whose media can't flow leaves the visitor talking to nobody.
        if not sess.connected.is_set() or sess.done.is_set():
            raise web.HTTPConflict(text="this phone is not connected yet; wait a moment")
        if (held := self._held(handle)) and held is not door:
            raise web.HTTPConflict(text=f"hang up at the {held.name} first")
        await self._result(door.answer(handle, sess, self.names.get(handle, "")))
        if sess.done.is_set():  # dropped while the door was answering
            await self._result(door.hangup(handle))
            raise web.HTTPConflict(text="connection lost while answering")
        return web.Response(status=204)

    async def hangup(self, request: web.Request) -> web.StreamResponse:
        handle, _, door = await self._client(request)
        # A ringing door's call ends for everyone (unlocked from the ringing screen).
        await self._result((door or self._held(handle) or self.calls).hangup(handle, self.names.get(handle, "")))
        return web.Response(status=204)

    async def unlock(self, request: web.Request) -> web.StreamResponse:
        handle, _, door = await self._client(request)
        door = door or self.calls
        if door.lock is None:
            raise web.HTTPNotFound(text=f"no lock is set up at the {door.name}")
        name = self.names.get(handle, "a phone")
        log.info("%s: unlock requested by app %s", door.name, handle)
        try:
            await door.lock.unlock()
        except Exception as e:  # Bluetooth failures come in many types
            log.error("%s: unlock failed: %r", door.name, e)
            if self.history:
                self.history.add("unlock", door=door.name, by=name, ok=False)
            raise web.HTTPBadGateway(text="the lock did not respond; try again") from e
        if self.history:
            self.history.add("unlock", door=door.name, by=name, ok=True)
        return web.Response(status=204)

    async def photo(self, request: web.Request) -> web.StreamResponse:
        """The visitor's photo for ?door=<id>&call=<callId>, once the state has "picture"."""
        door = self.doors.get(request.query.get("door", ""))
        if not door or not door.picture or door.picture[0] != request.query.get("call"):
            raise web.HTTPNotFound(text="no photo of that visitor")
        return web.Response(body=door.picture[1], content_type="image/jpeg")

    async def recent(self, request: web.Request) -> web.StreamResponse:
        return web.json_response({"events": self.history.recent() if self.history else []})

    def _ringer(self) -> object:
        if self.ringer is None:
            raise web.HTTPNotFound(text="ringing is not set up (butler needs --data and --fcm-account)")
        return self.ringer

    async def phone_add(self, request: web.Request) -> web.StreamResponse:
        ringer, body = self._ringer(), await self._json(request)
        try:
            ringer.add(body.get("type"), body.get("token"), body.get("name"))
        except ValueError as e:
            raise web.HTTPBadRequest(text=str(e)) from e
        return web.Response(status=204)

    async def phone_remove(self, request: web.Request) -> web.StreamResponse:
        self._ringer().remove((await self._json(request)).get("token"))
        return web.Response(status=204)

    @staticmethod
    async def _result(coro: object) -> None:
        """Maps call errors to statuses the app can show."""
        try:
            await coro
        except (calls.AlreadyAnswered, calls.NoCall) as e:
            raise web.HTTPConflict(text=str(e)) from e
        except calls.NotYours as e:
            raise web.HTTPForbidden(text=str(e)) from e
        except (TimeoutError, OSError, ValueError) as e:
            log.error("door request failed: %r", e)
            raise web.HTTPBadGateway(text="the door did not respond") from e
