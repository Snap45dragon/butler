"""The KV8413 door station over its private SIP dialect.

Registers the button identities, reports rings, answers with the door's own
SDP attributes copied (needed for two-way audio), hangs up, and carries the
answered call's RTP. Everything here was proven at the real door; see
docs/kv8413-findings.md.
"""

import asyncio
import logging
import secrets
import struct
import time
from collections.abc import Callable
from dataclasses import dataclass, field
from typing import Protocol

from . import sip

log = logging.getLogger("butler.door")

BUTTONS = ["10010110001", "10010110002", "10010110003", "10010110004"]
T1 = 0.5  # SIP retransmission base interval (RFC 3261 §17)


class NoCall(Exception):
    pass


class NotRinging(Exception):
    pass


class NotAnswered(Exception):
    pass


class Handler(Protocol):
    """Receives the door's events and the answered call's RTP. Called on the
    event loop; must not block."""

    def door_ringing(self, call_id: str, button: int) -> None: ...
    def door_ended(self, call_id: str, button: int, reason: str) -> None: ...
    def door_audio(self, pkt: bytes) -> None: ...
    def door_video(self, pkt: bytes) -> None: ...


@dataclass
class SeqCounter:
    """Counts one RTP stream's packets, gaps and late/duplicate arrivals."""

    packets: int = 0
    lost: int = 0
    unordered: int = 0
    last: int | None = None

    def add(self, seq: int) -> None:
        self.packets += 1
        if self.last is not None:
            d = (seq - self.last) & 0xFFFF
            if d == 0 or d >= 0x8000:
                self.unordered += 1
                return
            self.lost += d - 1
        self.last = seq


@dataclass
class Call:
    id: str
    button: int
    invite: sip.Msg
    source: tuple[str, int]
    to_tag: str = field(default_factory=sip.token)
    answered: bool = False
    acked: asyncio.Event = field(default_factory=asyncio.Event)
    ended: asyncio.Future = field(default_factory=lambda: asyncio.get_running_loop().create_future())
    # Our talk stream, set when answered.
    dest: tuple[str, int] = ("", 0)
    ssrc: int = 0
    seq: int = 0
    ts: int = 0
    audio_in: SeqCounter = field(default_factory=SeqCounter)
    video_in: SeqCounter = field(default_factory=SeqCounter)


def rtp_packet(marker: bool, pt: int, seq: int, ts: int, ssrc: int, payload: bytes) -> bytes:
    """A minimal RTP packet (RFC 3550): version 2, no extensions or CSRCs."""
    return struct.pack("!BBHII", 0x80, (0x80 if marker else 0) | pt, seq & 0xFFFF, ts & 0xFFFFFFFF, ssrc) + payload


class _UDP(asyncio.DatagramProtocol):
    def __init__(self, on_packet: Callable[[bytes, tuple[str, int]], None]) -> None:
        self.on_packet = on_packet

    def datagram_received(self, data: bytes, addr: tuple[str, int]) -> None:
        self.on_packet(data, addr)


class Door:
    def __init__(
        self,
        station: str,
        local_ip: str,
        handler: Handler,
        *,
        sip_port: int = 5060,
        audio_port: int = 40000,
        buttons: list[str] = BUTTONS,
        expires: int = 300,
        ring_timeout: float = 70,
        trace: bool = False,
    ) -> None:
        host, _, port = station.rpartition(":")
        if not host or not port.isdigit():
            raise ValueError(f"door address {station!r} must be host:port")
        self.station = (host, int(port))
        self.local_ip, self.sip_port = local_ip, sip_port
        self.audio_port, self.video_port = audio_port, audio_port + 2  # RTCP takes +1
        self.users = {u: i + 1 for i, u in enumerate(buttons)}
        self.buttons = len(self.users)
        self.h, self.expires, self.ring_timeout, self.trace = handler, expires, ring_timeout, trace
        self.call: Call | None = None
        self._pending: dict[str, asyncio.Future] = {}  # client transactions by branch
        self._sip = self._audio = None
        # One Call-ID and CSeq per identity across refreshes (RFC 3261 §10.2).
        self._reg = {u: [sip.token(16) + "@butler", 0] for u in self.users}

    # --- running --------------------------------------------------------

    async def run(self) -> None:
        """Listen, keep every button registered and handle calls until
        cancelled; then end any call and un-register."""
        loop = asyncio.get_running_loop()
        self._sip, _ = await loop.create_datagram_endpoint(
            lambda: _UDP(self._on_sip), local_addr=(self.local_ip, self.sip_port)
        )
        self._audio, _ = await loop.create_datagram_endpoint(
            lambda: _UDP(lambda d, a: self._on_rtp(d, a, "audio")), local_addr=(self.local_ip, self.audio_port)
        )
        video, _ = await loop.create_datagram_endpoint(
            lambda: _UDP(lambda d, a: self._on_rtp(d, a, "video")), local_addr=(self.local_ip, self.video_port)
        )
        log.info("door connected: %s:%d, %d buttons", *self.station, len(self.users))
        try:
            async with asyncio.TaskGroup() as tg:
                for user in self.users:
                    tg.create_task(self._keep_registered(user))
        finally:
            await self._shutdown()
            for t in (self._sip, self._audio, video):
                t.close()

    async def _shutdown(self) -> None:
        # Ends the call while the socket is open, so the door isn't left
        # holding it for up to 300 s; then un-registers every button.
        if c := self.call:
            if c.answered:
                await self._bye(c, "shutdown")
            else:
                self._reject(c, "shutdown")
        await asyncio.gather(*(self._register(u, 0) for u in self.users), return_exceptions=True)

    async def _keep_registered(self, user: str) -> None:
        backoff, ok = 2.0, False
        while True:
            try:
                granted = await self._register(user, self.expires)
                wait = max(granted * 0.6, 5)  # refresh at 60%, never spin
                log.log(logging.DEBUG if ok else logging.INFO, "registered %s, refresh in %.0f s", user, wait)
                ok, backoff = True, 2.0
            except (TimeoutError, OSError, ValueError) as e:
                log.warning("register %s failed: %s; retry in %.0f s", user, e, backoff)
                ok, wait, backoff = False, backoff, min(backoff * 2, 60)
            await asyncio.sleep(wait)

    async def _register(self, user: str, expires: int) -> int:
        # The KV8413 accepts a plain REGISTER with no password (findings §2.1).
        reg = self._reg[user]
        reg[1] += 1
        call_id, cseq = reg
        host, port = self.station
        aor = f"<sip:{user}@{host}>"
        req = sip.Msg(
            f"REGISTER sip:{host}:{port} SIP/2.0",
            [
                ("From", f"{aor};tag={sip.token()}"),
                ("To", aor),
                ("Call-ID", call_id),
                ("CSeq", f"{cseq} REGISTER"),
                ("Contact", f"<sip:{user}@{self.local_ip}:{self.sip_port}>"),
                ("Expires", str(expires)),
                ("Max-Forwards", "70"),
                ("User-Agent", "butler"),
            ],
        )
        res = await self._request(req, self.station, timeout=3 if expires == 0 else 10)
        if res.status != 200:
            raise ValueError(f"REGISTER rejected: {res.first}")
        return sip.granted_expires(res, user, expires)

    # --- SIP transport ----------------------------------------------------

    def _send(self, msg: sip.Msg, addr: tuple[str, int]) -> None:
        data = msg.encode()
        if self.trace:
            log.debug("SEND -> %s:%d\n%s", *addr, data.decode("utf-8", "replace"))
        self._sip.sendto(data, addr)

    async def _request(self, req: sip.Msg, addr: tuple[str, int], timeout: float) -> sip.Msg:
        """Sends a non-INVITE request, retransmitting until a final response."""
        branch = "z9hG4bK" + sip.token()
        req.headers.insert(0, ("Via", f"SIP/2.0/UDP {self.local_ip}:{self.sip_port};rport;branch={branch}"))
        fut = self._pending[branch] = asyncio.get_running_loop().create_future()
        try:
            async with asyncio.timeout(timeout):
                interval = T1
                while True:
                    self._send(req, addr)
                    try:
                        return await asyncio.wait_for(asyncio.shield(fut), interval)
                    except TimeoutError:
                        interval = min(interval * 2, 4)
        finally:
            self._pending.pop(branch, None)

    def _on_sip(self, data: bytes, addr: tuple[str, int]) -> None:
        if self.trace:
            log.debug("RECV <- %s:%d\n%s", *addr, data.decode("utf-8", "replace"))
        try:
            msg = sip.parse(data)
        except (ValueError, UnicodeError) as e:
            log.debug("ignored a malformed SIP packet from %s: %s", addr[0], e)
            return
        if msg.is_response:
            if msg.status >= 200 and (fut := self._pending.get(msg.branch)) and not fut.done():
                fut.set_result(msg)
            return
        handler = {"INVITE": self._on_invite, "ACK": self._on_ack, "CANCEL": self._on_cancel, "BYE": self._on_bye}.get(
            msg.method
        )
        if handler:
            handler(msg, addr)
        elif msg.method in ("OPTIONS", "NOTIFY", "INFO", "MESSAGE"):
            # Keep-alives and the door's <sipMsg> messages (findings §2.7).
            self._send(sip.response(msg, 200, "OK", sip.token()), addr)
        else:
            log.warning("unhandled SIP method %s", msg.method)
            self._send(sip.response(msg, 501, "Not Implemented", sip.token()), addr)

    def _contact(self, c: Call) -> tuple[str, str]:
        # Each identity gets its own Contact, so the door's BYE names the button.
        user = next(u for u, b in self.users.items() if b == c.button)
        return "Contact", f"<sip:{user}@{self.local_ip}:{self.sip_port}>"

    def _respond(self, c: Call, code: int, reason: str, *extra: tuple[str, str], body: bytes = b"") -> sip.Msg:
        res = sip.response(c.invite, code, reason, c.to_tag, self._contact(c), *extra, body=body)
        self._send(res, c.source)
        return res

    # --- calls ------------------------------------------------------------

    def _on_invite(self, req: sip.Msg, addr: tuple[str, int]) -> None:
        if addr[0] != self.station[0]:
            log.warning("INVITE from %s, not the door; refused", addr[0])
            return self._send(sip.response(req, 403, "Forbidden", sip.token()), addr)
        if (c := self.call) and c.id == req.call_id:
            return self._respond(c, 180, "Ringing") if not c.answered else None  # a retransmission
        button = self.users.get(sip.uri_user(req.uri) or sip.uri_user(req.get("To")))
        if not button:
            return self._send(sip.response(req, 404, "Not Found", sip.token()), addr)
        if self.call:  # the door ends its own call before ringing again
            return self._send(sip.response(req, 486, "Busy Here", sip.token()), addr)
        c = self.call = Call(req.call_id, button, req, addr)
        self._respond(c, 100, "Trying")
        self._respond(c, 180, "Ringing")
        log.info("ringing: button %d, call %s", button, c.id)
        self.h.door_ringing(c.id, button)
        asyncio.get_running_loop().call_later(self.ring_timeout, self._ring_timeout, c)

    def _ring_timeout(self, c: Call) -> None:
        if self.call is c and not c.answered:
            log.warning("door never ended the unanswered call; giving up")
            self._reject(c, "timeout")

    def _reject(self, c: Call, reason: str) -> None:
        # Stops the door ringing the visitor. Not retransmitted: the door may
        # not ACK it in a way that matches (findings §2.4.2), and one is enough.
        self._respond(c, 480, "Temporarily Unavailable")
        self._end(c, reason)

    def _on_cancel(self, req: sip.Msg, addr: tuple[str, int]) -> None:
        c = self.call
        if not c or c.id != req.call_id or c.answered:
            return self._send(sip.response(req, 481, "Call/Transaction Does Not Exist", sip.token()), addr)
        self._send(sip.response(req, 200, "OK", c.to_tag), addr)
        self._respond(c, 487, "Request Terminated")
        self._end(c, "cancelled")  # the visitor gave up or the door's ring limit passed

    def _on_ack(self, req: sip.Msg, addr: tuple[str, int]) -> None:
        if (c := self.call) and c.id == req.call_id:
            c.acked.set()

    def _on_bye(self, req: sip.Msg, addr: tuple[str, int]) -> None:
        c = self.call
        if not c or c.id != req.call_id:
            return self._send(sip.response(req, 481, "Call/Transaction Does Not Exist", sip.token()), addr)
        self._send(sip.response(req, 200, "OK", c.to_tag), addr)
        self._end(c, "door-hangup")  # a button press or the door's talk limit

    def _end(self, c: Call, reason: str) -> None:
        if self.call is not c:
            return
        self.call = None
        c.ended.set_result(reason)
        a, v = c.audio_in, c.video_in
        if a.packets or v.packets:
            # Lost video packets freeze the picture until the next keyframe (2 s).
            log.info(
                "call media from the door: audio %d (%d lost), video %d (%d lost, %d late or duplicate)",
                a.packets,
                a.lost,
                v.packets,
                v.lost,
                v.unordered,
            )
        log.info("call ended: %s", reason)
        self.h.door_ended(c.id, c.button, reason)

    def _get(self, call_id: str) -> Call:
        if not (c := self.call) or c.id != call_id:
            raise NoCall()
        return c

    async def answer(self, call_id: str) -> None:
        """Answers the ringing call; returns once the door has ACKed, so media flows."""
        c = self._get(call_id)
        if c.answered:
            raise NotRinging()
        body = sip.answer_sdp(c.invite.body, self.local_ip, self.audio_port, self.video_port, int(time.time()))
        dest = sip.audio_addr(c.invite.body)
        if dest[0] != self.station[0]:  # the microphone goes to the door and nowhere else
            raise ValueError(f"offer asks for audio at {dest[0]}, which is not the door")
        c.dest, c.ssrc, c.seq, c.ts = dest, secrets.randbits(32), secrets.randbits(16), 0
        c.answered = True  # before the 200 OK: the door's media starts at once
        res = self._respond(c, 200, "OK", ("Content-Type", "application/sdp"), body=body)
        interval = T1
        try:
            async with asyncio.timeout(32):  # retransmit the 200 OK until ACKed
                while not c.acked.is_set():
                    if c.ended.done():
                        raise NoCall()
                    try:
                        await asyncio.wait_for(c.acked.wait(), interval)
                    except TimeoutError:
                        self._send(res, c.source)
                        interval = min(interval * 2, 4)
        except TimeoutError:
            # The door may think the call is up: hang up there too.
            await self._bye(c, "failed")
            raise
        log.info("answered call %s", c.id)

    async def hangup(self, call_id: str) -> None:
        """Ends the answered call. Ringing calls can't be hung up: they end
        when the visitor or the door gives up, so others can still answer."""
        c = self._get(call_id)
        if not c.answered:
            raise NotAnswered()
        await self._bye(c, "hangup")

    async def _bye(self, c: Call, reason: str) -> None:
        """BYE straight to the door's Contact (its :5060) with no Route: a BYE
        through the Record-Route proxy is ignored (findings §2.4.1)."""
        inv = c.invite
        target = inv.get("Contact")
        bye = sip.Msg(
            f"BYE {target.strip('<>').split(';')[0]} SIP/2.0",
            [
                ("From", sip.with_tag(inv.get("To"), c.to_tag)),
                ("To", inv.get("From")),
                ("Call-ID", c.id),
                ("CSeq", f"{inv.cseq[0] + 1} BYE"),
                self._contact(c),
                ("Max-Forwards", "70"),
            ],
        )
        self._end(c, reason)  # media stops either way
        try:
            res = await self._request(bye, sip.uri_hostport(target), timeout=5)
            if res.status != 200:
                log.error("BYE rejected: %s", res.first)
        except (TimeoutError, ValueError) as e:
            log.error("BYE failed (%s); the door ends the call at its talk limit", e or "no answer")

    # --- media ------------------------------------------------------------

    def _on_rtp(self, pkt: bytes, addr: tuple[str, int], kind: str) -> None:
        # Only the door's packets, only during an answered call: nothing
        # else on the LAN can inject media.
        c = self.call
        if addr[0] != self.station[0] or not c or not c.answered or len(pkt) < 12:
            return
        counter = c.audio_in if kind == "audio" else c.video_in
        if not counter.packets:
            log.info("door %s started", kind)
        counter.add(int.from_bytes(pkt[2:4]))
        (self.h.door_audio if kind == "audio" else self.h.door_video)(pkt)

    def send_audio(self, frame: bytes) -> None:
        """Sends one 40 ms PCMU frame (320 bytes, the size the door plays) to
        the door during the answered call; dropped otherwise."""
        c = self.call
        if not c or not c.answered:
            return
        self._audio.sendto(rtp_packet(c.ts == 0, 0, c.seq, c.ts, c.ssrc, frame), c.dest)
        c.seq, c.ts = c.seq + 1, c.ts + len(frame)  # PCMU: one byte per sample
