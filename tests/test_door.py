"""The door against a fake KV8413 on the loopback interface."""

import asyncio
import contextlib
import socket
from types import SimpleNamespace

import pytest

from butler import door, sip
from butler.door import Door, rtp_packet

IP = "127.0.0.1"


def free_port(even_pair: bool = False) -> int:
    while True:
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
            s.bind((IP, 0))
            port = s.getsockname()[1]
        if not even_pair:
            return port
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s, contextlib.suppress(OSError):
            s.bind((IP, port + 2))
            return port


class Events:
    def __init__(self) -> None:
        self.log: list[tuple] = []
        self.changed = asyncio.Event()

    def _add(self, *e: object) -> None:
        self.log.append(e)
        self.changed.set()

    def door_ringing(self, call_id: str, button: int) -> None:
        self._add("ringing", call_id, button)

    def door_ended(self, call_id: str, button: int, reason: str) -> None:
        self._add("ended", call_id, button, reason)

    def door_audio(self, pkt: bytes) -> None:
        self._add("audio", pkt)

    def door_video(self, pkt: bytes) -> None:
        self._add("video", pkt)

    async def wait(self, kind: str) -> tuple:
        async with asyncio.timeout(3):
            while not (found := [e for e in self.log if e[0] == kind]):
                self.changed.clear()
                await self.changed.wait()
        return found[-1]


class FakeDoor(asyncio.DatagramProtocol):
    """The station: a proxy port that registers and calls, and a UA port that takes BYEs."""

    def __init__(self) -> None:
        self.inbox: asyncio.Queue[tuple[sip.Msg, tuple]] = asyncio.Queue()
        self.registered: set[str] = set()

    def datagram_received(self, data: bytes, addr: tuple) -> None:
        msg = sip.parse(data)
        if msg.method == "REGISTER":  # accepted with no password, no Expires (findings §2.1)
            user = sip.uri_user(msg.get("To"))
            (self.registered.discard if msg.get("Expires") == "0" else self.registered.add)(user)
            self.transport.sendto(sip.response(msg, 200, "OK", "reg").encode(), addr)
        else:
            self.inbox.put_nowait((msg, addr))

    def connection_made(self, transport: asyncio.DatagramTransport) -> None:
        self.transport = transport

    async def next(self, first: str) -> tuple[sip.Msg, tuple]:
        async with asyncio.timeout(3):
            while True:
                msg, addr = await self.inbox.get()
                if msg.first.startswith(first):
                    return msg, addr


@pytest.fixture
async def rig():
    loop = asyncio.get_running_loop()
    proxy_port, ua_port, rtp_port = free_port(), free_port(), free_port()
    fake = FakeDoor()
    proxy, _ = await loop.create_datagram_endpoint(lambda: fake, local_addr=(IP, proxy_port))
    ua, _ = await loop.create_datagram_endpoint(lambda: fake, local_addr=(IP, ua_port))
    rtp_in: asyncio.Queue[bytes] = asyncio.Queue()
    rtp, _ = await loop.create_datagram_endpoint(
        lambda: door._UDP(lambda d, a: rtp_in.put_nowait(d)), local_addr=(IP, rtp_port)
    )
    events = Events()
    d = Door(
        f"{IP}:{proxy_port}", IP, events, sip_port=free_port(), audio_port=free_port(even_pair=True), ring_timeout=2
    )
    task = asyncio.create_task(d.run())
    async with asyncio.timeout(3):
        while len(fake.registered) < 4:
            await asyncio.sleep(0.01)

    def invite(call_id: str = "c1", user: str = "10010110002") -> bytes:
        offer = (
            f"v=0\r\nc=IN IP4 {IP}\r\na=responseType:0\r\na=lockNum:1\r\n"
            f"m=audio {rtp_port} RTP/AVP 0\r\nm=video {rtp_port + 10} RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n"
        )
        return (
            f"INVITE sip:{user}@{IP}:{d.sip_port} SIP/2.0\r\n"
            f"Via: SIP/2.0/UDP {IP}:{proxy_port};branch=z9hG4bK{call_id}\r\n"
            f"From: <sip:10010100000@{IP}>;tag=door\r\nTo: <sip:{user}@{IP}:{proxy_port}>\r\n"
            f"Call-ID: {call_id}\r\nCSeq: 20 INVITE\r\nContact: <sip:10010100000@{IP}:{ua_port}>\r\n"
            f"Content-Type: application/sdp\r\nContent-Length: {len(offer)}\r\n\r\n{offer}"
        ).encode()

    yield SimpleNamespace(
        door=d,
        fake=fake,
        events=events,
        invite=invite,
        rtp_in=rtp_in,
        send=lambda data: proxy.sendto(data, (IP, d.sip_port)),
        send_rtp=lambda data, port: rtp.sendto(data, (IP, port)),
    )
    task.cancel()
    with contextlib.suppress(asyncio.CancelledError):
        await task
    assert not fake.registered  # un-registered on the way out
    for t in (proxy, ua, rtp):
        t.close()


async def ring(rig) -> sip.Msg:
    rig.send(rig.invite())
    await rig.fake.next("SIP/2.0 100")
    ringing, _ = await rig.fake.next("SIP/2.0 180")
    assert "<sip:10010110002@" in ringing.get("Contact")  # the Contact names the button
    assert await rig.events.wait("ringing") == ("ringing", "c1", 2)
    return ringing


async def answer(rig) -> sip.Msg:
    task = asyncio.create_task(rig.door.answer("c1"))
    ok, _ = await rig.fake.next("SIP/2.0 200")
    assert b"a=responseType:0" in ok.body and b"lockNum" not in ok.body
    assert not task.done()  # waits for the ACK
    rig.send(b"ACK sip:x SIP/2.0\r\nCall-ID: c1\r\nCSeq: 20 ACK\r\n\r\n")
    await task
    return ok


async def test_answer_talk_and_door_hangup(rig) -> None:
    await ring(rig)
    ok = await answer(rig)

    rig.send_rtp(rtp_packet(False, 0, 7, 0, 1, b"\xff" * 320), rig.door.audio_port)
    assert (await rig.events.wait("audio"))[1][12:] == b"\xff" * 320
    rig.door.send_audio(b"\x01" * 320)
    pkt = await asyncio.wait_for(rig.rtp_in.get(), 3)
    assert pkt[1] == 0x80 and pkt[12:] == b"\x01" * 320  # PCMU, marker on the first packet

    to = ok.get("To")
    rig.send(
        f"BYE sip:x SIP/2.0\r\nVia: SIP/2.0/UDP {IP}:1;branch=z9hG4bKbye\r\nCall-ID: c1\r\n"
        f"From: <sip:10010100000@{IP}>;tag=door\r\nTo: {to}\r\nCSeq: 21 BYE\r\n\r\n".encode()
    )
    assert (await rig.fake.next("SIP/2.0 200"))[0].cseq == (21, "BYE")
    assert await rig.events.wait("ended") == ("ended", "c1", 2, "door-hangup")


async def test_our_hangup_goes_straight_to_the_door_ua(rig) -> None:
    await ring(rig)
    await answer(rig)
    hangup = asyncio.create_task(rig.door.hangup("c1"))
    bye, addr = await rig.fake.next("BYE")
    assert addr[1] == rig.door.sip_port and not bye.get("Route")
    assert bye.get("To") == f"<sip:10010100000@{IP}>;tag=door" and bye.cseq == (21, "BYE")
    rig.fake.transport.sendto(sip.response(bye, 200, "OK", "x").encode(), addr)
    await hangup
    assert await rig.events.wait("ended") == ("ended", "c1", 2, "hangup")


async def test_cancel_while_ringing(rig) -> None:
    ringing = await ring(rig)
    with pytest.raises(door.NotAnswered):
        await rig.door.hangup("c1")  # ringing calls are left for others to answer
    rig.send(
        f"CANCEL sip:x SIP/2.0\r\nVia: SIP/2.0/UDP {IP}:1;branch=z9hG4bKc1\r\nCall-ID: c1\r\n"
        f"From: <sip:10010100000@{IP}>;tag=door\r\nTo: <sip:10010110002@{IP}>\r\nCSeq: 20 CANCEL\r\n\r\n".encode()
    )
    terminated, _ = await rig.fake.next("SIP/2.0 487")
    assert terminated.get("To") == ringing.get("To")  # same To-tag, or the door won't ACK (findings §2.4.3)
    assert await rig.events.wait("ended") == ("ended", "c1", 2, "cancelled")
    with pytest.raises(door.NoCall):
        await rig.door.answer("c1")


async def test_ring_timeout_rejects(rig) -> None:
    await ring(rig)
    await rig.fake.next("SIP/2.0 480")  # ring_timeout is 2 s in the rig
    assert await rig.events.wait("ended") == ("ended", "c1", 2, "timeout")


async def test_busy_and_unknown_identity(rig) -> None:
    await ring(rig)
    rig.send(rig.invite("c2"))
    await rig.fake.next("SIP/2.0 486")
    rig.send(rig.invite("c3", user="999"))
    await rig.fake.next("SIP/2.0 404")


async def test_media_is_dropped_until_answered(rig) -> None:
    await ring(rig)
    rig.send_rtp(rtp_packet(False, 0, 1, 0, 1, b"x" * 160), rig.door.audio_port)
    await asyncio.sleep(0.1)
    assert not [e for e in rig.events.log if e[0] == "audio"]


@pytest.mark.parametrize(
    "seqs, want", [([1, 2, 3], (3, 0, 0)), ([1, 4], (2, 2, 0)), ([5, 5, 4], (3, 0, 2)), ([65535, 0], (2, 0, 0))]
)
def test_seq_counter(seqs: list[int], want: tuple) -> None:
    c = door.SeqCounter()
    for s in seqs:
        c.add(s)
    assert (c.packets, c.lost, c.unordered) == want
