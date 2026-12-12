"""Relays a door call's media to a browser over WebRTC (aiortc).

The door sends PCMU audio and H.264 video; browsers play both natively. So
nothing is transcoded: the door's packets are unwrapped and handed to aiortc
as already-encoded packets, which it re-wraps (re-splitting video to WebRTC's
packet size) and encrypts. The browser's microphone becomes the 40 ms PCMU
frames the door plays. See docs/decisions/0001-call-audio-path.md.
"""

import asyncio
import logging
import struct
from collections.abc import Callable
from fractions import Fraction

import av
from aiortc import MediaStreamTrack, RTCConfiguration, RTCPeerConnection, RTCRtpSender, RTCSessionDescription
from aiortc.codecs.g711 import PcmuEncoder
from aiortc.codecs.h264 import h264_depayload
from aiortc.mediastreams import MediaStreamError

log = logging.getLogger("butler.bridge")

TALK_FRAME = 320  # 40 ms of 8 kHz PCMU: the door's own packet size


def rtp_parse(pkt: bytes) -> tuple[bool, int, int, int, bytes]:
    """(marker, payload type, sequence number, timestamp, payload) of an RTP
    packet; ValueError if it is malformed."""
    try:
        b0, b1, seq, ts = struct.unpack_from("!BBHI", pkt)
        start = 12 + 4 * (b0 & 0x0F)
        if b0 & 0x10:  # header extension
            start += 4 + 4 * struct.unpack_from("!H", pkt, start + 2)[0]
    except struct.error as e:
        raise ValueError("bad RTP packet") from e
    end = len(pkt) - (pkt[-1] if b0 & 0x20 else 0)  # padding
    if start > end:
        raise ValueError("bad RTP packet")
    return bool(b1 & 0x80), b1 & 0x7F, seq, ts, pkt[start:end]


class Rebase:
    """Keeps one stream's timestamps continuous across calls.

    A browser session outlives door calls, and every call starts a new RTP
    stream. Spacing inside a call is kept; a new call (a jump in sequence or
    time) continues one step after the last. Duplicates and late packets
    (Wi-Fi does both) are dropped: they would corrupt the picture.
    """

    def __init__(self, max_jump: int, step: int) -> None:
        self.max_jump, self.step = max_jump, step
        self.seq = self.ts = None
        self.out = 0

    def next(self, seq: int, ts: int) -> int | None:
        if self.seq is not None:
            dseq = (seq - self.seq) & 0xFFFF
            if dseq == 0 or dseq > 0xFFFF - 100:
                return None  # duplicate or late
            dts = (ts - self.ts) & 0xFFFFFFFF
            self.out += dts if dseq <= 100 and dts <= self.max_jump else self.step
        self.seq, self.ts = seq, ts
        return self.out


class DoorTrack(MediaStreamTrack):
    """A track fed with encoded packets, which aiortc sends without re-encoding."""

    def __init__(self, kind: str) -> None:
        super().__init__()
        self.kind = kind
        self.q: asyncio.Queue[av.Packet] = asyncio.Queue(maxsize=100)

    def put(self, payload: bytes, pts: int, rate: int) -> None:
        packet = av.Packet(payload)
        packet.pts, packet.time_base = pts, Fraction(1, rate)
        if self.q.full():
            self.q.get_nowait()  # the browser fell behind: drop the oldest
        self.q.put_nowait(packet)

    async def recv(self) -> av.Packet:
        return await self.q.get()


def _codecs(kind: str, mime: str) -> list:
    return [c for c in RTCRtpSender.getCapabilities(kind).codecs if c.mimeType == mime]


class Session:
    """One browser's connection. on_talk gets the microphone as 40 ms PCMU frames."""

    def __init__(self, on_talk: Callable[[bytes], None]) -> None:
        self.pc = RTCPeerConnection(RTCConfiguration(iceServers=[]))  # LAN only: no STUN
        self.audio, self.video = DoorTrack("audio"), DoorTrack("video")
        self.audio_clock = Rebase(2 * 8000, 320)  # 2 s jumps mean a new call
        self.video_clock = Rebase(2 * 90000, 3600)
        self.frame = bytearray()  # the video frame being assembled
        self.frame_pts: int | None = None
        self.connected, self.done = asyncio.Event(), asyncio.Event()
        self.on_talk = on_talk
        self._talk_task: asyncio.Task | None = None

        @self.pc.on("connectionstatechange")
        def _state() -> None:
            log.info("WebRTC connection %s", self.pc.connectionState)
            if self.pc.connectionState == "connected":
                self.connected.set()
            elif self.pc.connectionState in ("failed", "closed"):
                self.done.set()

        @self.pc.on("track")
        def _track(track: MediaStreamTrack) -> None:
            if track.kind == "audio":
                self._talk_task = asyncio.create_task(self._talk(track))

    async def answer(self, offer_sdp: str) -> str:
        """Answers the browser's offer, which already holds its ICE candidates
        (no trickle), so signalling is one HTTP request. Only PCMU and H.264
        are offered back, the door's own codecs."""
        for track, mime in ((self.audio, "audio/PCMU"), (self.video, "video/H264")):
            sender = self.pc.addTrack(track)
            t = next(t for t in self.pc.getTransceivers() if t.sender is sender)
            t.setCodecPreferences(_codecs(track.kind, mime))
        await self.pc.setRemoteDescription(RTCSessionDescription(offer_sdp, "offer"))
        await self.pc.setLocalDescription(await self.pc.createAnswer())  # gathers all candidates
        return self.pc.localDescription.sdp

    async def _talk(self, track: MediaStreamTrack) -> None:
        encoder, buf = PcmuEncoder(), bytearray()
        try:
            while True:
                payloads, _ = encoder.encode(await track.recv())
                buf += b"".join(payloads)
                while len(buf) >= TALK_FRAME:
                    self.on_talk(bytes(buf[:TALK_FRAME]))
                    del buf[:TALK_FRAME]
        except MediaStreamError:
            pass  # the connection closed

    def send_audio(self, pkt: bytes) -> None:
        try:
            _, pt, seq, ts, payload = rtp_parse(pkt)
        except ValueError:
            return
        if pt == 0 and (pts := self.audio_clock.next(seq, ts)) is not None:  # PCMU only
            self.audio.put(payload, pts, 8000)

    def send_video(self, pkt: bytes) -> None:
        """Collects the door's RTP packets into whole frames (Annex B), one
        per timestamp, and sends each frame when its last packet arrives."""
        try:
            marker, _, seq, ts, payload = rtp_parse(pkt)
        except ValueError:
            return
        if (pts := self.video_clock.next(seq, ts)) is None:
            return
        if pts != self.frame_pts:
            self.frame.clear()  # a frame whose last packet was lost
            self.frame_pts = pts
        try:
            self.frame += h264_depayload(payload)
        except ValueError:
            return  # a packet type the door has not been seen sending
        if marker:
            self.video.put(bytes(self.frame), pts, 90000)
            self.frame.clear()

    async def close(self) -> None:
        if self._talk_task:
            self._talk_task.cancel()
        await self.pc.close()
        self.done.set()
