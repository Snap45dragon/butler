"""The call page and its API: live call state as Server-Sent Events, the
WebRTC connection, answer, hang up, unlock, and turning on push alerts.

Several doors share one server: requests name the door by id ("door"), and a request
without one is for the first door, as the web page sends."""

import asyncio
import hmac
import json
import logging
import secrets
from collections.abc import Callable
from pathlib import Path

from aiohttp import web

from . import calls
from .bridge import Session

log = logging.getLogger("butler.web")
STATIC = Path(__file__).with_name("static")
COOKIE = "butler"
COOKIE_AGE = 400 * 24 * 3600  # Chrome's maximum; renewed on every visit so an installed app stays signed in
# Served without the cookie: they hold no secrets, and the browser fetches the
# manifest and its icons without cookies.
OPEN_FILES = {
    "app.js": "text/javascript",
    "style.css": "text/css",
    "sw.js": "text/javascript",
    "manifest.webmanifest": "application/manifest+json",
    "offline.html": "text/html",
    "icon-192.png": "image/png",
    "icon-512.png": "image/png",
    "badge-96.png": "image/png",
}
MAX_PAGES = 8
CSP = "default-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"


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
        phones: object | None = None,
        ringer: object | None = None,
        history: object | None = None,
    ) -> None:
        if len(token) < 16:
            raise ValueError("the web token must be at least 16 characters")
        if not doors:
            raise ValueError("at least one door")
        self.doors, self.token, self.new_session = {d.id: d for d in doors}, token, new_session
        self.calls = doors[0]  # the first door: the web page's
        self.phones, self.ringer, self.history = phones, ringer, history
        self.pages: dict[str, tuple[str, Session]] = {}  # secret page id -> (public handle, session)
        self.names: dict[str, str] = {}  # handle -> the phone's name, if it gave one
        self.pending = 0
        self.watchers: set[asyncio.Task] = set()
        self.app = web.Application(middlewares=[security_headers])
        self.app.add_routes(
            [
                web.get("/", self.page),
                *(web.get(f"/{name}", self.file) for name in OPEN_FILES),
                web.get("/api/events", self.authed(self.events)),
                web.post("/api/connect", self.authed(self.connect)),
                web.post("/api/answer", self.authed(self.answer)),
                web.post("/api/hangup", self.authed(self.hangup)),
                web.post("/api/unlock", self.authed(self.unlock)),
                web.get("/api/history", self.authed(self.recent)),
                web.post("/api/phones", self.authed(self.phone_add)),
                web.delete("/api/phones", self.authed(self.phone_remove)),
                web.get("/api/push/key", self.authed(self.push_key)),
                web.post("/api/push/subscribe", self.authed(self.push_subscribe)),
                web.post("/api/push/unsubscribe", self.authed(self.push_unsubscribe)),
                web.post("/api/push/test", self.authed(self.push_test)),
            ]
        )

    def _valid(self, t: str | None) -> bool:
        return bool(t) and hmac.compare_digest(t.encode(), self.token.encode())

    async def page(self, request: web.Request) -> web.StreamResponse:
        # The start-up link carries the token once; it is swapped for a
        # cookie so it doesn't stay in the address bar or history.
        if t := request.query.get("t"):
            if not self._valid(t):
                raise web.HTTPUnauthorized(text="This link is not valid. Use the link printed by butler.")
            raise self._sign_in(web.HTTPSeeOther("/"), t, request)
        if not self._valid(t := request.cookies.get(COOKIE)):
            raise web.HTTPUnauthorized(text="Open the link printed by butler to use this page.")
        return self._sign_in(web.FileResponse(STATIC / "index.html"), t, request)

    @staticmethod
    def _sign_in(res: web.StreamResponse, token: str, request: web.Request) -> web.StreamResponse:
        # Lax, not Strict: Android treats opening the installed app (or a notification)
        # as arriving from another app and would hold back a Strict cookie. POSTs are
        # still protected by the X-Butler header, and Lax isn't sent on cross-site POSTs.
        res.set_cookie(COOKIE, token, max_age=COOKIE_AGE, httponly=True, samesite="Lax", secure=request.secure)
        return res

    async def file(self, request: web.Request) -> web.StreamResponse:
        name = request.path.lstrip("/")
        return web.FileResponse(STATIC / name, headers={"Content-Type": OPEN_FILES[name]})

    def authed(self, handler: Callable) -> Callable:
        """Requires the app's `Authorization: Bearer <token>`, or the browser's
        cookie. Cookie POSTs also need the X-Butler header: a cross-site page
        can't add custom headers without a CORS preflight, which is never
        allowed, so this blocks request forgery. A bearer token is never sent
        by a browser on its own, so it needs no such check."""

        async def wrapped(request: web.Request) -> web.StreamResponse:
            scheme, _, bearer = request.headers.get("Authorization", "").partition(" ")
            if scheme.lower() == "bearer":
                if not self._valid(bearer):
                    raise web.HTTPUnauthorized(text="not signed in")
            elif not self._valid(request.cookies.get(COOKIE)):
                raise web.HTTPUnauthorized(text="not signed in")
            elif request.method == "POST" and request.headers.get("X-Butler") != "1":
                raise web.HTTPForbidden(text="missing X-Butler header")
            return await handler(request)

        return wrapped

    async def events(self, request: web.Request) -> web.StreamResponse:
        res = web.StreamResponse(headers={"Content-Type": "text/event-stream"})
        await res.prepare(request)
        # The app asks for every door's states; the web page follows the first door only.
        doors = list(self.doors.values()) if request.query.get("doors") == "all" else [self.calls]
        queues = {d.subscribe(): d for d in doors}
        gets = {asyncio.ensure_future(q.get()): q for q in queues}
        try:
            while True:
                done, _ = await asyncio.wait(gets, timeout=25, return_when=asyncio.FIRST_COMPLETED)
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
        """Answers a page's WebRTC offer while nothing rings, so answering is instant."""
        body = await self._json(request)
        offer, name = body.get("offer") or {}, body.get("name", "")
        if offer.get("type") != "offer" or not isinstance(offer.get("sdp"), str):
            raise web.HTTPBadRequest(text="expected an SDP offer")
        if not isinstance(name, str) or len(name) > 40:
            raise web.HTTPBadRequest(text="name: up to 40 characters")
        if len(self.pages) + self.pending >= MAX_PAGES:
            raise web.HTTPServiceUnavailable(text="too many open call pages; close one")
        page_id, handle = secrets.token_hex(16), secrets.token_hex(6)  # the handle is public
        self.pending += 1
        try:
            sess = self.new_session(lambda frame: self._talk(handle, frame))
            try:
                sdp = await asyncio.wait_for(sess.answer(offer["sdp"]), 10)
            except Exception as e:
                await sess.close()
                log.warning("browser offer failed: %s", e)
                raise web.HTTPBadRequest(text="could not answer the offer") from e
        finally:
            self.pending -= 1
        self.pages[page_id] = (handle, sess)
        if name.strip():
            self.names[handle] = name.strip()
        task = asyncio.create_task(self._watch(page_id, handle, sess))
        self.watchers.add(task)  # held so it isn't garbage collected mid-call
        task.add_done_callback(self.watchers.discard)
        log.info("call page %s connected from %s", handle, request.remote)
        return web.json_response(
            {
                "clientId": page_id,
                "handle": handle,
                "unlock": self.calls.lock is not None,  # the first door's, for the web page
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

    async def _watch(self, page_id: str, handle: str, sess: Session) -> None:
        """Forgets a page when its connection ends; closes one that never connects."""
        try:
            await asyncio.wait_for(sess.connected.wait(), 30)
            await sess.done.wait()
        except TimeoutError:
            log.warning("call page %s never connected", handle)
        await sess.close()
        self.pages.pop(page_id, None)
        self.names.pop(handle, None)
        for d in self.doors.values():
            await d.peer_gone(handle)
        log.info("call page %s disconnected", handle)

    def _talk(self, handle: str, frame: bytes) -> None:
        for d in self.doors.values():
            d.talk(handle, frame)  # only the door this page holds takes it

    def _held(self, handle: str) -> calls.Calls | None:
        return next((d for d in self.doors.values() if d.state["status"] == "answered" and d.holder == handle), None)

    async def _page(self, request: web.Request) -> tuple[str, Session, calls.Calls | None]:
        """The page's handle and session, and the door it names (None if it names none)."""
        body = await self._json(request)
        if not (p := self.pages.get(body.get("clientId"))):
            raise web.HTTPNotFound(text="unknown client; reload the page")
        if "door" not in body:
            return *p, None
        if not (door := self.doors.get(body["door"])):
            raise web.HTTPNotFound(text="unknown door")
        return *p, door

    async def answer(self, request: web.Request) -> web.StreamResponse:
        handle, sess, door = await self._page(request)
        door = door or self.calls
        # Answering for a page whose media can't flow leaves the visitor talking to nobody.
        if not sess.connected.is_set() or sess.done.is_set():
            raise web.HTTPConflict(text="this page is not connected yet; wait a moment or reload")
        if (held := self._held(handle)) and held is not door:
            raise web.HTTPConflict(text=f"hang up at the {held.name} first")
        await self._result(door.answer(handle, sess, self.names.get(handle, "")))
        if sess.done.is_set():  # dropped while the door was answering
            await self._result(door.hangup(handle))
            raise web.HTTPConflict(text="connection lost while answering")
        return web.Response(status=204)

    async def hangup(self, request: web.Request) -> web.StreamResponse:
        handle, _, door = await self._page(request)
        await self._result((door or self._held(handle) or self.calls).hangup(handle))
        return web.Response(status=204)

    async def unlock(self, request: web.Request) -> web.StreamResponse:
        handle, _, door = await self._page(request)
        door = door or self.calls
        if door.lock is None:
            raise web.HTTPNotFound(text=f"no lock is set up at the {door.name}")
        name = self.names.get(handle, "a phone")
        log.info("%s: unlock requested by page %s", door.name, handle)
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

    def _phones(self) -> object:
        if self.phones is None:
            raise web.HTTPNotFound(text="alerts are not set up (butler needs --data)")
        return self.phones

    async def push_key(self, request: web.Request) -> web.StreamResponse:
        return web.json_response({"key": self._phones().vapid.public_key})

    async def push_subscribe(self, request: web.Request) -> web.StreamResponse:
        phones, body = self._phones(), await self._json(request)
        try:
            phones.add(body.get("subscription"), body.get("name"))
        except ValueError as e:
            raise web.HTTPBadRequest(text=str(e)) from e
        return web.Response(status=204)

    async def push_unsubscribe(self, request: web.Request) -> web.StreamResponse:
        self._phones().remove((await self._json(request)).get("endpoint"))
        return web.Response(status=204)

    async def push_test(self, request: web.Request) -> web.StreamResponse:
        phones, endpoint = self._phones(), (await self._json(request)).get("endpoint")
        if not any(p["subscription"]["endpoint"] == endpoint for p in phones.phones):
            raise web.HTTPNotFound(text="this phone has no alerts turned on")
        # renotify: replacing a notification that is still showing is otherwise silent
        message = {
            "title": "Doorbell alerts are on",
            "body": "A visitor will show up like this.",
            "tag": "test",
            "renotify": True,
        }
        status = (await phones.send(message, only=endpoint, urgency="high", ttl=60)).get(endpoint)
        if status != 201:
            raise web.HTTPBadGateway(text=f"the push service refused the test alert (status {status})")
        return web.Response(status=204)

    @staticmethod
    async def _result(coro: object) -> None:
        """Maps call errors to statuses the page can show."""
        try:
            await coro
        except (calls.AlreadyAnswered, calls.NoCall) as e:
            raise web.HTTPConflict(text=str(e)) from e
        except calls.NotYours as e:
            raise web.HTTPForbidden(text=str(e)) from e
        except (TimeoutError, OSError, ValueError) as e:
            log.error("door request failed: %r", e)
            raise web.HTTPBadGateway(text="the door did not respond") from e
