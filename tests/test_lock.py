import pytest

from butler import lock as lock_module
from butler.lock import Lock

ADDRESS = "AA:BB:CC:DD:EE:FF"


class FakeManager:
    def __init__(self, device: object | None) -> None:
        self.device = device

    def async_ble_device_from_address(self, address: str, connectable: bool) -> object | None:
        assert address == ADDRESS and connectable
        return self.device


class FakePushLock:
    def __init__(self) -> None:
        self.device, self.unlocked = None, False

    def set_ble_device(self, device: object) -> None:
        self.device = device

    async def unlock(self) -> None:
        self.unlocked = True


def make(monkeypatch: pytest.MonkeyPatch, device: object | None) -> Lock:
    monkeypatch.setattr(lock_module.habluetooth, "get_manager", lambda: FakeManager(device))
    monkeypatch.setattr(lock_module.asyncio, "sleep", lambda s: _noop())
    lock = Lock("proxy.local", None, ADDRESS, "00" * 16, 1)
    lock.lock = FakePushLock()
    return lock


async def _noop() -> None:
    return None


async def test_unlock_uses_the_device_the_proxy_heard(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, device := object())
    await lock.unlock()
    assert lock.lock.device is device and lock.lock.unlocked


async def test_unlock_out_of_range(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, None)
    with pytest.raises(LookupError):
        await lock.unlock()
    assert not lock.lock.unlocked
