"""Which doors butler answers, from the settings (secrets.env or the environment).

The first door uses the plain names (BUTLER_DOOR, BUTLER_LOCK_ADDRESS, …); door n uses
the same names with _n after the first word: BUTLER_DOOR_2, BUTLER_DOOR_2_NAME,
BUTLER_LOCK_2_ADDRESS, BUTLER_PROXY_2_HOST, and so on. Each door station gets its own
SIP and media ports, and each lock its own Bluetooth proxy.
"""

from collections.abc import Mapping
from dataclasses import dataclass

MAX_DOORS = 4
LOCK_PARTS = ("PROXY_HOST", "LOCK_ADDRESS", "LOCK_KEY", "LOCK_SLOT")


def var(n: int, name: str) -> str:
    """The setting `name` (e.g. "LOCK_ADDRESS") for door n: BUTLER_LOCK_ADDRESS, BUTLER_LOCK_2_ADDRESS."""
    first, _, rest = name.partition("_")
    return f"BUTLER_{first}{'' if n == 1 else f'_{n}'}{'_' + rest if rest else ''}"


@dataclass(frozen=True)
class LockSettings:
    proxy_host: str
    proxy_key: str | None
    address: str
    key: str
    slot: int


@dataclass(frozen=True)
class DoorSettings:
    id: str  # "1", "2", …: stable, used by the apps
    name: str  # shown to people, e.g. "Basement"
    station: str  # the door station's SIP server, host:5065
    lock: LockSettings | None


def lock_settings(s: Mapping[str, str], n: int) -> LockSettings | None:
    """Door n's lock, or None if it has none. The proxy alone doesn't set one up."""
    names = [var(n, p) for p in LOCK_PARTS]
    if not s.get(var(n, "LOCK_ADDRESS")):
        return None
    if missing := [k for k in names if not s.get(k)]:
        raise ValueError(f"the lock needs all of {', '.join(names)}; missing {', '.join(missing)}")
    try:
        slot = int(s[var(n, "LOCK_SLOT")])
    except ValueError as e:
        raise ValueError(f"{var(n, 'LOCK_SLOT')} must be a number") from e
    key = s.get(var(n, "PROXY_KEY")) or s.get("BUTLER_PROXY_KEY") or None
    return LockSettings(s[var(n, "PROXY_HOST")], key, s[var(n, "LOCK_ADDRESS")], s[var(n, "LOCK_KEY")], slot)


def read(s: Mapping[str, str], first: str | None = None) -> list[DoorSettings]:
    """The doors in the settings; `first` (from --door) overrides BUTLER_DOOR. Raises
    ValueError with a message for people."""
    doors = []
    for n in range(1, MAX_DOORS + 1):
        station = (first if n == 1 else None) or s.get(var(n, "DOOR"))
        if not station:
            if n == 1:
                raise ValueError("--door (or BUTLER_DOOR) is needed: the door's SIP server, host:5065")
            break
        if ":" not in station:
            raise ValueError(f"{var(n, 'DOOR')} must be host:port, e.g. <door-ip>:5065")
        name = (s.get(var(n, "DOOR_NAME")) or "").strip() or ("Front door" if n == 1 else f"Door {n}")
        if len(name) > 40:
            raise ValueError(f"{var(n, 'DOOR_NAME')}: up to 40 characters")
        doors.append(DoorSettings(str(n), name, station, lock_settings(s, n)))
    for n in range(len(doors) + 2, MAX_DOORS + 2):
        if s.get(var(n, "DOOR")):
            raise ValueError(f"{var(n, 'DOOR')} is set but {var(n - 1, 'DOOR')} isn't; number the doors 2, 3, …")
    hosts = [d.lock.proxy_host for d in doors if d.lock]
    if len(set(hosts)) != len(hosts):
        raise ValueError("each lock needs its own Bluetooth proxy (BUTLER_PROXY_HOST, BUTLER_PROXY_2_HOST, …)")
    if len({d.name for d in doors}) != len(doors):
        raise ValueError("give each door its own name (BUTLER_DOOR_NAME, BUTLER_DOOR_2_NAME, …)")
    return doors
