import asyncio

import pytest
from yalexs_ble.const import DoorStatus, LockStatus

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


class FakeYale:
    """yalexs-ble's Lock: commands need a connection, and one object serves one
    connection (it keeps a dropped connection's state)."""

    def __init__(self, fails: list[int]) -> None:
        self.connected, self.used, self.closed, self.fails = False, False, False, fails
        self.connects = self.unlocks = self.pings = self.disconnects = 0

    @property
    def is_connected(self) -> bool:
        return self.connected

    async def connect(self) -> None:
        assert not self.used, "a used yalexs-ble Lock was reconnected"
        self.used = True
        if self.fails[0]:
            self.fails[0] -= 1
            raise TimeoutError("no answer")
        self.connects += 1
        self.connected = True

    async def force_unlock(self) -> None:
        assert self.connected
        self.unlocks += 1

    async def lock_status(self) -> object:
        assert self.connected
        self.pings += 1
        return type("Status", (), {"name": "LOCKED"})()

    async def door_status(self) -> object:
        return type("Status", (), {"name": "CLOSED"})()

    async def disconnect(self) -> None:
        self.closed = True
        if self.connected:
            self.disconnects += 1
            self.connected = False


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
    monkeypatch.setattr(lock_module, "FIND_INTERVAL", 0)
    monkeypatch.setattr(lock_module, "KEEP_ALIVE", 0.01)
    monkeypatch.setattr(lock_module, "RETRY", 0.01)
    lock = Lock("proxy.local", None, ADDRESS, "00" * 16, 1)
    lock.proxy, lock.fails, lock.made = FakeProxy(), [0], []

    def new_yale() -> FakeYale:
        lock.made.append(FakeYale(lock.fails))
        return lock.made[-1]

    lock.new_yale = new_yale
    return lock


def total(lock: Lock, name: str) -> int:
    return sum(getattr(y, name) for y in lock.made)


def connected(lock: Lock) -> bool:
    return any(y.connected for y in lock.made)


async def test_unlock_connects_unlocks_and_disconnects(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, device := object())
    await lock.unlock()
    await lock.settled()
    assert lock.device is device
    assert (total(lock, "connects"), total(lock, "unlocks"), total(lock, "disconnects")) == (1, 1, 1)


async def test_prepare_connects_in_the_background(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, object())
    lock.prepare()
    assert total(lock, "connects") == 0  # returns at once; the call isn't held up
    await asyncio.sleep(0.005)
    assert connected(lock)
    await lock.unlock()  # only sends the command
    await lock.settled()
    assert (total(lock, "connects"), total(lock, "unlocks"), connected(lock)) == (1, 1, False)


async def test_release_disconnects_and_stops_holding(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, object())
    lock.prepare()
    await asyncio.sleep(0.005)
    lock.release()
    await lock.settled()
    await asyncio.sleep(0.03)
    assert (connected(lock), total(lock, "connects"), total(lock, "disconnects")) == (False, 1, 1)


async def test_each_connection_uses_a_fresh_lock_object(monkeypatch: pytest.MonkeyPatch) -> None:
    # A reused yalexs-ble Lock keeps the dropped connection's state: AuthError (GATT 133).
    lock = make(monkeypatch, object())
    for _ in range(2):  # two calls, each unlocking
        lock.prepare()
        await asyncio.sleep(0.005)
        await lock.unlock()
        await lock.settled()
    assert len(lock.made) == 2 and total(lock, "unlocks") == 2 and not connected(lock)


async def test_holding_keeps_alive_and_reconnects(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, object())
    lock.fails[0] = 1  # the first try fails
    lock.prepare()
    await asyncio.sleep(0.05)
    assert connected(lock) and total(lock, "pings") > 0  # pinged so the lock doesn't drop it
    assert lock.made[0].closed  # the failed try was closed
    lock.made[-1].connected = False  # the lock dropped the connection
    await asyncio.sleep(0.05)
    assert connected(lock) and total(lock, "connects") == 2
    await lock.stop()
    assert not connected(lock)


async def test_unlock_out_of_range(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, None)
    with pytest.raises(LookupError):
        await lock.unlock()
    assert lock.made == []


async def test_state(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, object())
    assert await lock.state() == ("LOCKED", "CLOSED")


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
    manager = type("M", (), {"async_ble_device_from_address": lambda self, a, c: next(answers)})()
    monkeypatch.setattr(lock_module.habluetooth, "get_manager", lambda: manager)
    assert await lock.find() is device


async def test_reports_the_lock_state_during_a_call(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, object())
    lock.on_status = (seen := []).append
    lock.prepare()
    assert seen == [{"status": "connecting"}]
    await asyncio.sleep(0.005)
    assert seen[-1] == {"status": "connected", "lock": "LOCKED", "door": "CLOSED"}
    lock.pushed([LockStatus.UNLOCKED, DoorStatus.OPENED])  # the lock notifies changes
    assert seen[-1] == {"status": "connected", "lock": "UNLOCKED", "door": "OPENED"}
    await lock.unlock()
    assert {"status": "unlocking", "lock": "UNLOCKED", "door": "OPENED"} in seen
    assert seen[-1]["status"] == "unlocked"  # stays shown while the call goes on
    lock.release()  # the call ended
    await lock.settled()
    assert seen[-1] is None


async def test_reports_retrying(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, object())
    lock.on_status = (seen := []).append
    lock.fails[0] = 1
    lock.prepare()
    await asyncio.sleep(0.05)
    assert {"status": "retrying"} in seen and seen[-1]["status"] == "connected"
    await lock.stop()


async def test_no_reports_outside_a_call(monkeypatch: pytest.MonkeyPatch) -> None:
    lock = make(monkeypatch, object())
    lock.on_status = (seen := []).append
    await lock.unlock()
    lock.pushed([LockStatus.LOCKED])
    await lock.settled()
    assert seen == []


async def test_two_locks_set_up_bluetooth_once(monkeypatch: pytest.MonkeyPatch) -> None:
    import butler.lock

    setups = []

    async def set_up() -> None:
        setups.append(1)
        await asyncio.sleep(0)

    monkeypatch.setattr(butler.lock, "_set_up_bluetooth", set_up)
    await asyncio.gather(butler.lock.bluetooth(), butler.lock.bluetooth())
    await butler.lock.bluetooth()
    assert setups == [1]
