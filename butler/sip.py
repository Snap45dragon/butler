"""SIP messages and SDP, just enough for the KV8413's private SIP dialect.

See docs/kv8413-findings.md §2. Every rule here was tested at the real door.
"""

import re
import secrets
from dataclasses import dataclass, field

# Compact header names (RFC 3261 §7.3.3) the door might use.
COMPACT = {
    "i": "Call-ID",
    "f": "From",
    "t": "To",
    "v": "Via",
    "m": "Contact",
    "l": "Content-Length",
    "c": "Content-Type",
}


def token(n: int = 8) -> str:
    return secrets.token_hex(n)


@dataclass
class Msg:
    first: str  # "INVITE sip:... SIP/2.0" or "SIP/2.0 200 OK"
    headers: list[tuple[str, str]] = field(default_factory=list)
    body: bytes = b""

    @property
    def method(self) -> str:
        return "" if self.is_response else self.first.split()[0]

    @property
    def is_response(self) -> bool:
        return self.first.startswith("SIP/2.0 ")

    @property
    def status(self) -> int:
        return int(self.first.split()[1]) if self.is_response else 0

    @property
    def uri(self) -> str:
        return self.first.split()[1]

    def get(self, name: str) -> str:
        return next((v for k, v in self.headers if k.lower() == name.lower()), "")

    def get_all(self, name: str) -> list[str]:
        return [v for k, v in self.headers if k.lower() == name.lower()]

    @property
    def call_id(self) -> str:
        return self.get("Call-ID")

    @property
    def cseq(self) -> tuple[int, str]:
        n, method = self.get("CSeq").split()
        return int(n), method

    @property
    def branch(self) -> str:
        m = re.search(r";\s*branch=([^;,\s]+)", self.get("Via"))
        return m.group(1) if m else ""

    def encode(self) -> bytes:
        lines = [self.first, *(f"{k}: {v}" for k, v in self.headers if k != "Content-Length")]
        lines.append(f"Content-Length: {len(self.body)}")
        return ("\r\n".join(lines) + "\r\n\r\n").encode() + self.body


def parse(data: bytes) -> Msg:
    head, _, body = data.partition(b"\r\n\r\n")
    first, *lines = head.decode("utf-8", "replace").split("\r\n")
    headers = []
    for line in lines:
        if line[:1] in " \t" and headers:  # folded continuation line
            headers[-1] = (headers[-1][0], headers[-1][1] + " " + line.strip())
            continue
        name, _, value = line.partition(":")
        name = name.strip()
        headers.append((COMPACT.get(name.lower(), name) if len(name) == 1 else name, value.strip()))
    msg = Msg(first, headers, body)
    if length := msg.get("Content-Length"):
        msg.body = body[: int(length)]
    if not (msg.is_response or msg.first.endswith(" SIP/2.0")):
        raise ValueError(f"not a SIP message: {first[:40]!r}")
    return msg


def uri_user(uri: str) -> str:
    """The user part of a SIP URI or name-addr: <sip:1001@host> -> 1001."""
    m = re.search(r"sips?:([^@;>]+)@", uri)
    return m.group(1) if m else ""


def uri_hostport(uri: str) -> tuple[str, int]:
    """The host and port of a SIP URI or name-addr, port 5060 if absent."""
    m = re.search(r"sips?:(?:[^@;>]+@)?([^:;>]+)(?::(\d+))?", uri)
    if not m:
        raise ValueError(f"no host in {uri!r}")
    return m.group(1), int(m.group(2) or 5060)


def with_tag(addr: str, tag: str) -> str:
    return addr if ";tag=" in addr else f"{addr};tag={tag}"


def response(req: Msg, code: int, reason: str, to_tag: str, *extra: tuple[str, str], body: bytes = b"") -> Msg:
    """A response to req. Every response to one INVITE must use the same
    to_tag, or the door sends no ACK (findings §2.4.3)."""
    headers = [("Via", v) for v in req.get_all("Via")]
    if 100 < code < 300:
        headers += [("Record-Route", r) for r in req.get_all("Record-Route")]
    headers += [
        ("From", req.get("From")),
        ("To", req.get("To") if code == 100 else with_tag(req.get("To"), to_tag)),
        ("Call-ID", req.call_id),
        ("CSeq", req.get("CSeq")),
        *extra,
    ]
    return Msg(f"SIP/2.0 {code} {reason}", headers, body)


# --- SDP -------------------------------------------------------------------

# Offer attributes never echoed: lockNum relates to the door's relay and its
# meaning is unknown (findings §2.5).
WITHHELD = {"lockNum"}


@dataclass
class Media:
    kind: str
    port: str
    proto: str
    formats: list[str]
    rtpmap: dict[str, str] = field(default_factory=dict)
    fmtp: dict[str, str] = field(default_factory=dict)
    conn: str = ""  # media-level c= address

    def h264(self) -> str:
        return next((pt for pt in self.formats if self.rtpmap.get(pt, "").upper().startswith("H264/")), "")


def _lines(sdp: bytes) -> list[str]:
    return [line.strip() for line in sdp.decode("utf-8", "replace").splitlines() if line.strip()]


def _conn(line: str) -> str:
    f = line[2:].split()
    return f[2] if len(f) == 3 else ""


def media_sections(sdp: bytes) -> tuple[list[str], str, list[Media]]:
    """The session-level a= lines, the session c= address and the m= sections."""
    attrs, conn, media = [], "", []
    for line in _lines(sdp):
        if line.startswith("m="):
            f = line[2:].split()
            if len(f) >= 3:
                media.append(Media(f[0], f[1], f[2], f[3:]))
        elif not media:
            if line.startswith("a="):
                attrs.append(line)
            elif line.startswith("c="):
                conn = _conn(line)
        elif line.startswith(("a=rtpmap:", "a=fmtp:")):
            key, _, value = line.partition(" ")
            pt = key.split(":", 1)[1]
            (media[-1].rtpmap if line.startswith("a=rtpmap:") else media[-1].fmtp)[pt] = value
        elif line.startswith("c="):
            media[-1].conn = _conn(line)
    return attrs, conn, media


def answer_sdp(offer: bytes, local_ip: str, audio_port: int, video_port: int, session_id: int) -> bytes:
    """Our answer to the door's offer.

    The door only plays our audio when the answer copies its session-level
    a= attributes (findings §2.5). One m= line per offered m= line (RFC 3264):
    the first PCMU audio and the first H.264 video are accepted, the rest
    rejected with port 0.
    """
    attrs, _, media = media_sections(offer)
    out = [
        "v=0",
        f"o=butler {session_id} {session_id} IN IP4 {local_ip}",
        "s=Talk session",
        f"c=IN IP4 {local_ip}",
        "t=0 0",
    ]
    out += [a for a in attrs if a[2:].split(":")[0] not in WITHHELD]
    audio = video = False
    for m in media:
        if m.kind == "audio" and not audio and "0" in m.formats:
            audio = True
            out += [f"m=audio {audio_port} {m.proto} 0", "a=rtpmap:0 PCMU/8000", "a=sendrecv"]
        elif m.kind == "video" and not video and (pt := m.h264()):
            video = True
            out += [f"m=video {video_port} {m.proto} {pt}", f"a=rtpmap:{pt} {m.rtpmap[pt]}"]
            if pt in m.fmtp:
                out.append(f"a=fmtp:{pt} {m.fmtp[pt]}")
            out.append("a=sendrecv")  # what was tested at the door
        else:
            out.append(f"m={m.kind} 0 {m.proto} {m.formats[0] if m.formats else '0'}")
    if not audio:
        raise ValueError("offer has no PCMU audio")
    return ("\r\n".join(out) + "\r\n").encode()


def audio_addr(offer: bytes) -> tuple[str, int]:
    """Where the door wants our audio: the first m=audio port at its c= address."""
    _, conn, media = media_sections(offer)
    for m in media:
        if m.kind == "audio":
            if not (m.conn or conn) or m.port == "0":
                raise ValueError("offer's audio stream has no address")
            return m.conn or conn, int(m.port)
    raise ValueError("offer has no audio stream")


def granted_expires(res: Msg, user: str, requested: int) -> int:
    """How long the registrar kept our binding: our Contact's expires param,
    else the Expires header, else what we asked for (the KV8413 sends neither)."""
    for contact in res.get_all("Contact"):
        for entry in contact.split(","):
            if f"sip:{user}@" in entry and (m := re.search(r";\s*expires\s*=\s*(\d+)", entry, re.I)):
                return int(m.group(1))
    exp = res.get("Expires").strip()
    return int(exp) if exp.isdigit() else requested
