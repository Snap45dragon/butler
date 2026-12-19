"""A photo from the door station's camera, over ISAPI: a JPEG from
GET /ISAPI/Streaming/channels/101/picture with HTTP digest auth (findings §4).

ISAPI is plain HTTP on the LAN; the password never goes in a URL or the log."""

import logging

import aiohttp

log = logging.getLogger("butler.camera")
TIMEOUT = aiohttp.ClientTimeout(total=5)
MAX_SIZE = 2_000_000  # a 1280x720 JPEG is far smaller


class CameraError(Exception):
    pass


class Camera:
    def __init__(self, host: str, user: str, password: str) -> None:
        self.url = f"http://{host}/ISAPI/Streaming/channels/101/picture"
        self.auth = aiohttp.DigestAuthMiddleware(user, password)
        self.http: aiohttp.ClientSession | None = None  # made on the event loop, at first use

    async def picture(self) -> bytes:
        """One JPEG; CameraError, aiohttp.ClientError or TimeoutError if there is none."""
        if self.http is None:
            self.http = aiohttp.ClientSession(middlewares=(self.auth,), timeout=TIMEOUT)
        async with self.http.get(self.url) as res:
            if res.status != 200:
                raise CameraError(f"the camera answered HTTP {res.status}")
            data = bytearray()
            async for piece in res.content.iter_any():  # read() alone returns only what has arrived
                data += piece
                if len(data) > MAX_SIZE:
                    raise CameraError("the camera's photo is too large")
        if not data.startswith(b"\xff\xd8"):
            raise CameraError("the camera didn't send a JPEG")
        return bytes(data)

    async def close(self) -> None:
        if self.http:
            await self.http.close()
