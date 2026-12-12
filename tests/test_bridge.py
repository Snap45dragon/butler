import pytest
from aiortc import RTCPeerConnection, RTCSessionDescription

from butler.bridge import Rebase, Session, rtp_parse
from butler.door import rtp_packet


def test_rtp_parse() -> None:
    assert rtp_parse(rtp_packet(True, 96, 7, 9000, 1, b"abc")) == (True, 96, 7, 9000, b"abc")
    # A CSRC, a header extension and padding are all skipped.
    header = bytes([0xB1, 0x00]) + rtp_packet(False, 0, 1, 2, 3, b"")[2:]
    pkt = header + b"CSRC" + b"\xbe\xde\x00\x01EXTN" + b"hi\x00\x02"
    assert rtp_parse(pkt)[4] == b"hi"


def test_rebase() -> None:
    r = Rebase(max_jump=16000, step=320)
    assert [r.next(s, t) for s, t in [(10, 1000), (11, 1320), (11, 1320), (13, 1960), (12, 1640)]] == [
        0,
        320,
        None,
        960,
        None,
    ]  # a duplicate and a late packet are dropped, a gap is kept
    assert r.next(5000, 999_999) == 1280  # a new call continues one step on
    assert r.next(5001, 1_000_319) == 1600


async def test_video_frames_are_reassembled() -> None:
    s = Session(lambda frame: None)
    nal = bytes([0x65]) + b"x" * 3000  # an IDR slice, split in two FU-A fragments as the door does
    s.send_video(rtp_packet(False, 96, 1, 90000, 1, bytes([0x7C, 0x85]) + nal[1:1500]))
    s.send_video(rtp_packet(True, 96, 2, 90000, 1, bytes([0x7C, 0x45]) + nal[1500:]))
    s.send_video(rtp_packet(True, 96, 2, 90000, 1, bytes([0x7C, 0x45]) + nal[1500:]))  # Wi-Fi duplicate
    packet = s.video.q.get_nowait()
    assert bytes(packet) == b"\x00\x00\x00\x01" + nal and packet.pts == 0
    assert s.video.q.empty()

    s.send_audio(rtp_packet(False, 101, 1, 0, 1, b"dtmf"))  # not PCMU: dropped
    s.send_audio(rtp_packet(False, 0, 2, 320, 1, b"\xff" * 320))
    assert bytes(s.audio.q.get_nowait()) == b"\xff" * 320 and s.audio.q.empty()
    await s.close()


async def test_answer_offers_only_the_door_codecs() -> None:
    browser = RTCPeerConnection()
    browser.addTransceiver("audio", "sendrecv")
    browser.addTransceiver("video", "recvonly")
    await browser.setLocalDescription(await browser.createOffer())
    s = Session(lambda frame: None)
    answer = await s.answer(browser.localDescription.sdp)
    audio, video = answer.split("m=video")
    assert "PCMU/8000" in audio and "opus" not in audio
    assert "H264/90000" in video and "VP8" not in video
    await browser.setRemoteDescription(RTCSessionDescription(answer, "answer"))
    await s.close()
    await browser.close()


@pytest.mark.parametrize("bad", [b"\x80\x00", rtp_packet(False, 0, 1, 2, 3, b"")[:12].replace(b"\x80", b"\x8f", 1)])
def test_rtp_parse_rejects_short_packets(bad: bytes) -> None:
    with pytest.raises(ValueError):
        rtp_parse(bad)
    Session.send_audio(None, bad)  # dropped, not raised into the socket callback
