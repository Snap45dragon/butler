"""Firebase Cloud Messaging (the HTTP v1 API) without the Firebase SDK: an
OAuth token signed from the service-account key with cryptography, then one
high-priority data message per phone."""

import base64
import json
import time

import aiohttp
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import padding

SCOPE = "https://www.googleapis.com/auth/firebase.messaging"
SEND = "https://fcm.googleapis.com/v1/projects/{}/messages:send"
TIMEOUT = aiohttp.ClientTimeout(total=10)


def b64(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


class Refused(Exception):
    """FCM refused a message for a reason other than a forgotten phone."""


class Fcm:
    def __init__(self, http: aiohttp.ClientSession, account: dict) -> None:
        try:
            self.project, self.email = account["project_id"], account["client_email"]
            self.token_uri = account["token_uri"]
            self.key = serialization.load_pem_private_key(account["private_key"].encode(), None)
        except (KeyError, TypeError, ValueError) as e:
            raise ValueError("not a Firebase service-account key file") from e
        self.http, self.url = http, SEND.format(self.project)
        self.access, self.expires = "", 0.0

    @classmethod
    def from_env(cls, http: aiohttp.ClientSession, value: str) -> "Fcm":
        """The key file comes base64-encoded, one line in secrets.env."""
        try:
            account = json.loads(base64.b64decode(value, validate=True))
        except ValueError as e:
            raise ValueError("BUTLER_FCM_ACCOUNT must be the base64 of the service-account key file") from e
        return cls(http, account)

    def assertion(self, now: float) -> str:
        """The signed JWT traded for an access token (Google's OAuth for service accounts)."""
        claims = {"iss": self.email, "scope": SCOPE, "aud": self.token_uri, "iat": int(now), "exp": int(now) + 3600}
        signing_input = ".".join(
            b64(json.dumps(part, separators=(",", ":")).encode()) for part in ({"alg": "RS256", "typ": "JWT"}, claims)
        )
        signature = self.key.sign(signing_input.encode(), padding.PKCS1v15(), hashes.SHA256())
        return f"{signing_input}.{b64(signature)}"

    async def _access_token(self) -> str:
        now = time.time()
        if now < self.expires - 300:
            return self.access
        grant = {"grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer", "assertion": self.assertion(now)}
        async with self.http.post(self.token_uri, data=grant, timeout=TIMEOUT) as res:
            if res.status != 200:
                raise Refused(f"Google refused the service-account key: HTTP {res.status}")
            body = await res.json()
        self.access, self.expires = body["access_token"], now + int(body.get("expires_in", 3600))
        return self.access

    async def send(self, token: str, data: dict[str, str], ttl: int) -> bool:
        """Sends a data message; False if FCM has forgotten this phone (remove it)."""
        message = {"message": {"token": token, "data": data, "android": {"priority": "high", "ttl": f"{ttl}s"}}}
        headers = {"Authorization": f"Bearer {await self._access_token()}"}
        async with self.http.post(self.url, json=message, headers=headers, timeout=TIMEOUT) as res:
            if res.status == 404:  # UNREGISTERED: uninstalled, or the token was replaced
                return False
            if res.status != 200:
                raise Refused(f"HTTP {res.status}: {(await res.text())[:200]}")
        return True
