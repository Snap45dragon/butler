import asyncio

import pytest
from aiohttp import web
from aiohttp.test_utils import TestServer

from butler.camera import Camera, CameraError

JPEG = b"\xff\xd8\xff\xe0" + b"x" * 100


async def station(body: bytes = JPEG, status: int = 200, chunks: int = 1) -> TestServer:
    """A station's ISAPI picture endpoint behind digest auth, like the KV8413's (findings §4)."""

    async def picture(request: web.Request) -> web.Response:
        auth = request.headers.get("Authorization", "")
        if not auth.startswith('Digest username="viewer"') or "response=" not in auth:
            return web.Response(
                status=401, headers={"WWW-Authenticate": 'Digest realm="Hikvision", nonce="n1", qop="auth"'}
            )
        if chunks == 1:
            return web.Response(body=body, status=status, content_type="image/jpeg")
        res = web.StreamResponse(status=status, headers={"Content-Type": "image/jpeg"})
        await res.prepare(request)
        step = len(body) // chunks + 1
        for i in range(0, len(body), step):  # like the door, which sends a photo in pieces
            await res.write(body[i : i + step])
            await asyncio.sleep(0.01)
        await res.write_eof()
        return res

    app = web.Application()
    app.router.add_get("/ISAPI/Streaming/channels/101/picture", picture)
    server = TestServer(app)
    await server.start_server()
    return server


async def test_a_photo_with_digest_auth() -> None:
    server = await station()
    camera = Camera(f"{server.host}:{server.port}", "viewer", "secret")
    assert await camera.picture() == JPEG
    await camera.close()
    await server.close()


async def test_a_photo_sent_in_pieces_arrives_whole() -> None:
    big = JPEG + b"y" * 200_000
    server = await station(big, chunks=8)
    camera = Camera(f"{server.host}:{server.port}", "viewer", "secret")
    assert await camera.picture() == big
    await camera.close()
    await server.close()


@pytest.mark.parametrize("body, status", [(b"<html>not an image</html>", 200), (JPEG, 503)])
async def test_anything_but_a_jpeg_is_an_error(body: bytes, status: int) -> None:
    server = await station(body, status)
    camera = Camera(f"{server.host}:{server.port}", "viewer", "secret")
    with pytest.raises(CameraError):
        await camera.picture()
    await camera.close()
    await server.close()


async def test_a_wrong_password_is_an_error() -> None:
    server = await station()
    camera = Camera(f"{server.host}:{server.port}", "someone", "wrong")
    with pytest.raises(CameraError):
        await camera.picture()
    await camera.close()
    await server.close()
