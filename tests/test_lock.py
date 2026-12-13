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

    def async_last_service_info(self, address: str, connectable: bool) -> object | None:
        assert address == ADDRESS and connectable
        return type("Info", (), {"rssi": -70})() if self.device else None


class FakePushLock:
    """Like yalexs-ble's PushLock: commands fail until start() has run."""

    def __init__(self) -> None:
        self.device, self.unlocked, self.running = None, False, False

    async def start(self) -> object:
        self.running = True
        return self.cancel

    def cancel(self) -> None:
        self.running = False

    def set_ble_device(self, device: object) -> None:
        self.device = device

    async def unlock(self) -> None:
        if not self.running:
            raise RuntimeError("Lock operation not possible because not running")
        self.unlocked = True


class FakeProxy:
    async def start(self) -> None:
        pass

    async def stop(self) -> None:
        pass


class FakeBluetoothManager:
    async def async_setup(self) -> None:
        pass


def make(monkeypatch: pytest.MonkeyPatch, device: object | None) -> Lock:
    monkeypatch.setattr(lock_module.habluetooth, "get_manager", lambda: FakeManager(device))
    monkeypatch.setattr(lock_module.habluetooth, "BluetoothManager", FakeBluetoothManager)
    monkeypatch.setattr(lock_module.asyncio, "sleep", lambda s: _noop())
    lock = Lock("proxy.local", None, ADDRESS, "00" * 16, 1)
    lock.lock, lock.proxy = FakePushLock(), FakeProxy()
    return lock


async def _noop() -> None:
    return None


async def test_unlock_uses_the_device_the_proxy_heard(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, device := object())
    await lock.start()
    await lock.unlock()
    assert lock.lock.device is device and lock.lock.unlocked


async def test_unlock_out_of_range(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, None)
    await lock.start()
    with pytest.raises(LookupError):
        await lock.unlock()
    assert not lock.lock.unlocked


async def test_stop_stops_the_lock(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, object())
    await lock.start()
    await lock.stop()
    assert not lock.lock.running


async def test_start_routes_lock_connections_through_the_proxy(monkeypatch: pytest.MonkeyPatch) -> None:
    # yalexs-ble builds its Bluetooth client from bleak-retry-connector's class; left
    # alone that is the local BlueZ client, which can't use a device the proxy heard.
    import bleak_retry_connector
    import yalexs_ble.lock
    from habluetooth.usage import HaBleakClientWithServiceCache, uninstall_multiple_bleak_catcher

    monkeypatch.setattr(yalexs_ble.lock, "BleakClientWithServiceCache", yalexs_ble.lock.BleakClientWithServiceCache)
    lock = make(monkeypatch, object())
    await lock.start()
    try:
        assert yalexs_ble.lock.BleakClientWithServiceCache is HaBleakClientWithServiceCache
        assert bleak_retry_connector.BleakClientWithServiceCache is HaBleakClientWithServiceCache
    finally:
        uninstall_multiple_bleak_catcher()


@pytest.mark.parametrize(("device", "signal"), [(object(), -70), (None, None)])
async def test_signal(monkeypatch: pytest.MonkeyPatch, device: object | None, signal: int | None) -> None:
    assert make(monkeypatch, device).signal() == signal


async def test_find_waits_for_a_weak_lock(monkeypatch: pytest.MonkeyPatch) -> None:
    # At about -90 dBm the proxy can take tens of seconds to hear the lock.
    lock = make(monkeypatch, device := object())
    answers = iter([None] * 40 + [device])
    monkeypatch.setattr(
        lock_module.habluetooth,
        "get_manager",
        lambda: type("M", (), {"async_ble_device_from_address": lambda self, a, c: next(answers)})(),
    )
    assert await lock.find() is device
