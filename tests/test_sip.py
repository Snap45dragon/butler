import pytest

from butler import sip

# The KV8413's offer as captured on 2026-10-25, moved to the RFC 5737 range.
OFFER = (
    b"v=0\r\no=GK0974647 0 0 IN IP4 192.0.2.10\r\ns=Talk session\r\nc=IN IP4 192.0.2.10\r\nt=0 0\r\n"
    b"a=doorFloor:1\r\na=responseType:0\r\na=doorType:2\r\na=isSpecialType:0\r\na=isConfirm:0\r\n"
    b"a=version:V2.0.0\r\na=lockNum:1\r\na=isCall:1\r\n"
    b"m=audio 9654 RTP/AVP 98 115 0 8 103 104 100 18 \r\na=rtpmap:98 G7221/16000\r\na=rtpmap:115 OPUS/16000\r\n"
    b"a=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\na=sendrecv\r\n"
    b"m=video 9856 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n"
    b"a=fmtp:96 profile-level-id=42801F;packetization-mode=1\r\na=sendrecv\r\n"
)


@pytest.mark.parametrize(
    "offer, must_have, must_not",
    [
        (
            OFFER,
            [
                "c=IN IP4 192.0.2.20\r\n",
                "a=doorFloor:1\r\na=responseType:0\r\na=doorType:2\r\na=isSpecialType:0\r\n"
                "a=isConfirm:0\r\na=version:V2.0.0\r\na=isCall:1\r\nm=audio",
                "m=audio 40000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=sendrecv\r\n",
                "m=video 40002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n"
                "a=fmtp:96 profile-level-id=42801F;packetization-mode=1\r\na=sendrecv\r\n",
            ],
            ["lockNum"],
        ),
        (
            b"v=0\nm=audio 9 RTP/AVP 0\nm=application 9 UDP/BFCP *\n",
            ["m=audio 40000 RTP/AVP 0\r\n", "m=application 0 UDP/BFCP *\r\n"],
            [],
        ),
        (b"v=0\nm=audio 9 RTP/AVP 0\nm=video 9 RTP/AVP 97\na=rtpmap:97 VP8/90000\n", ["m=video 0 RTP/AVP 97\r\n"], []),
    ],
)
def test_answer_sdp(offer: bytes, must_have: list[str], must_not: list[str]) -> None:
    ans = sip.answer_sdp(offer, "192.0.2.20", 40000, 40002, 42).decode()
    for s in must_have:
        assert s in ans
    for s in must_not:
        assert s not in ans
    assert ans.count("m=") == offer.decode().count("m=")  # one answer line per offered stream


@pytest.mark.parametrize("offer", [b"v=0\nm=audio 9 RTP/AVP 8\na=rtpmap:8 PCMA/8000\n", b""])
def test_answer_sdp_needs_pcmu(offer: bytes) -> None:
    with pytest.raises(ValueError):
        sip.answer_sdp(offer, "192.0.2.20", 40000, 40002, 42)


@pytest.mark.parametrize(
    "sdp, want",
    [
        (OFFER, ("192.0.2.10", 9654)),
        (b"v=0\nc=IN IP4 10.0.0.1\nm=audio 5000 RTP/AVP 0\nc=IN IP4 10.0.0.9\n", ("10.0.0.9", 5000)),
        (b"v=0\nc=IN IP4 10.0.0.1\nm=video 5000 RTP/AVP 96\n", None),
        (b"v=0\nm=audio 5000 RTP/AVP 0\n", None),
    ],
)
def test_audio_addr(sdp: bytes, want: tuple | None) -> None:
    if want is None:
        with pytest.raises(ValueError):
            sip.audio_addr(sdp)
    else:
        assert sip.audio_addr(sdp) == want


INVITE = (
    b"INVITE sip:10010110001@192.0.2.20:5060 SIP/2.0\r\n"
    b"Via: SIP/2.0/UDP 192.0.2.10:5065;rport=5065;branch=z9hG4bKa\r\n"
    b"v: SIP/2.0/UDP 192.0.2.10:5060;rport=5060;branch=z9hG4bKb\r\n"
    b"Record-Route: <sip:192.0.2.10:5065;lr>\r\n"
    b"f: OUTDOOR STATION <sip:10010100000@192.0.2.10>;tag=door\r\n"
    b"To: <sip:10010110001@192.0.2.10:5065>\r\ni: 1783958194\r\nCSeq: 20 INVITE\r\n"
    b"Contact: <sip:10010100000@192.0.2.10:5060>\r\nContent-Length: 4\r\n\r\nbodyEXTRA"
)


def test_parse() -> None:
    m = sip.parse(INVITE)
    assert (m.method, m.call_id, m.cseq, m.branch) == ("INVITE", "1783958194", (20, "INVITE"), "z9hG4bKa")
    assert len(m.get_all("Via")) == 2  # compact "v" counts as Via
    assert m.body == b"body"  # Content-Length wins over trailing bytes
    assert sip.uri_user(m.uri) == "10010110001"
    assert sip.uri_hostport(m.get("Contact")) == ("192.0.2.10", 5060)
    assert sip.parse(m.encode()).headers == m.headers


def test_parse_rejects_garbage() -> None:
    with pytest.raises(ValueError):
        sip.parse(b"\x00\x01hello")


def test_responses_share_one_to_tag() -> None:
    inv = sip.parse(INVITE)
    ringing, ok = sip.response(inv, 180, "Ringing", "abc"), sip.response(inv, 487, "Request Terminated", "abc")
    assert ringing.get("To").endswith(";tag=abc") and ok.get("To") == ringing.get("To")
    assert ringing.get_all("Via") == inv.get_all("Via")
    assert ringing.get("Record-Route") and not ok.get("Record-Route")
    assert ";tag=" not in sip.response(inv, 100, "Trying", "abc").get("To")


@pytest.mark.parametrize(
    "contact, expires, want",
    [
        ("<sip:1001@10.0.0.2:5060>;expires=120", "", 120),
        ("<sip:other@10.0.0.3>;expires=50, <sip:1001@10.0.0.2>;Expires = 90", "", 90),
        ("", "200", 200),
        ("", "", 300),  # the KV8413 sends neither
    ],
)
def test_granted_expires(contact: str, expires: str, want: int) -> None:
    headers = [("Contact", contact)] if contact else []
    headers += [("Expires", expires)] if expires else []
    assert sip.granted_expires(sip.Msg("SIP/2.0 200 OK", headers), "1001", 300) == want
