"""The Yale lock, unlocked over Bluetooth through an ESPHome Bluetooth proxy.

This is what Home Assistant does behind the scenes: its Yale Access Bluetooth
integration uses the yalexs-ble library, and its ESPHome integration relays
Bluetooth through the proxy with bleak-esphome. Here the same two libraries
run without Home Assistant.

butler connects when a call starts ringing and stays connected until the call ends
or the door is unlocked, so Unlock only has to send the command. It doesn't stay
connected otherwise: a connected lock stops advertising, the Yale app can't reach it
over Bluetooth, and it uses more battery.

The lock needs its offline key and slot, which Home Assistant keeps in
.storage/core.config_entries (the yalexs_ble entry's "key" and "slot").
"""

import asyncio
import logging
import weakref
from collections.abc import Callable, Coroutine, Iterable

import habluetooth
import yalexs_ble.lock
from bleak.backends.device import BLEDevice
from bleak_esphome import APIConnectionManager
from habluetooth.usage import HaBleakClientWithServiceCache, install_multiple_bleak_catcher
from yalexs_ble.const import DoorStatus, LockStatus

log = logging.getLogger("butler.lock")

FIND_TRIES, FIND_INTERVAL = 60, 0.5  # up to 30 s: at a weak signal many advertisements are lost
KEEP_ALIVE = 20.0  # the lock drops idle connections; yalexs-ble's own keep-alive is 25 s
RETRY = 3.0


_ready: weakref.WeakKeyDictionary = weakref.WeakKeyDictionary()  # event loop -> setup task


async def _set_up_bluetooth() -> None:
    await habluetooth.BluetoothManager().async_setup()
    # Make bleak connect through the proxies rather than a local adapter, as Home
    # Assistant does. yalexs-ble imported the client class by name, so swap it too.
    install_multiple_bleak_catcher()
    yalexs_ble.lock.BleakClientWithServiceCache = HaBleakClientWithServiceCache


async def bluetooth() -> None:
    """Sets up the Bluetooth stack once; every lock's proxy then reports to it, and a
    lock connects through whichever proxy hears it best."""
    loop = asyncio.get_running_loop()
    if loop not in _ready:
        _ready[loop] = loop.create_task(_set_up_bluetooth())
    await asyncio.shield(_ready[loop])


class Lock:
    def __init__(self, proxy_host: str, proxy_key: str | None, address: str, key: str, slot: int) -> None:
        self.proxy_host = proxy_host
        self.proxy = APIConnectionManager({"address": proxy_host, "noise_psk": proxy_key or None})
        self.address = address
        self.key, self.slot = key, slot
        self.device: BLEDevice | None = None
        self.yale: yalexs_ble.lock.Lock | None = None  # the current connection
        self.busy = asyncio.Lock()  # one connect or command at a time
        self.holder: asyncio.Task | None = None
        self.tasks: set[asyncio.Task] = set()
        # While a call is on: {"status": connecting|connected|retrying|unlocking|unlocked,
        # "lock": a LockStatus name, "door": a DoorStatus name}; None otherwise.
        self.status: dict | None = None
        self.on_status: Callable[[dict | None], None] = lambda status: None

    async def start(self) -> None:
        """Connects to the proxy, which then reports the Bluetooth devices it hears."""
        await bluetooth()
        await self.proxy.start()
        log.info("Bluetooth proxy %s connected", self.proxy_host)

    async def stop(self) -> None:
        self.release()
        await self.settled()
        await self.proxy.stop()

    def prepare(self) -> None:
        """Connects in the background and stays connected until release()."""
        if self.holder is None or self.holder.done():
            self._report({"status": "connecting"})
            self.holder = self._spawn(self._hold())

    def release(self) -> None:
        """Stops holding the connection and disconnects; the call is over."""
        self._let_go()
        self._report(None)

    async def unlock(self) -> None:
        self._update(status="unlocking")
        try:
            async with self.busy, asyncio.timeout(60):
                await self._connect()
                await self.yale.force_unlock()  # unlock() would read the state first
        except BaseException:
            self._update(status="connected" if self.connected else "retrying")
            raise
        log.info("unlocked")
        self._update(status="unlocked")
        self._let_go()

    def pushed(self, values: Iterable[object]) -> None:
        """yalexs-ble's state callback: the lock notifies changes while connected."""
        for v in values:
            if isinstance(v, LockStatus):
                self._update(lock=v.name)
            elif isinstance(v, DoorStatus):
                self._update(door=v.name)

    async def state(self) -> tuple[str, str]:
        """The lock's and the door's state, e.g. ("LOCKED", "CLOSED"); stays connected."""
        async with self.busy, asyncio.timeout(60):
            await self._connect()
            return (await self.yale.lock_status()).name, (await self.yale.door_status()).name

    async def find(self) -> BLEDevice:
        # The proxy reports the advertisements it hears; the lock sends one every few seconds.
        for _ in range(FIND_TRIES):
            if device := habluetooth.get_manager().async_ble_device_from_address(self.address, True):
                return device
            await asyncio.sleep(FIND_INTERVAL)
        raise LookupError("the lock is not in range of the Bluetooth proxy")

    def signal(self) -> int | None:
        """The lock's last signal strength at the proxy in dBm, or None if not heard."""
        info = habluetooth.get_manager().async_last_service_info(self.address, True)
        return info.rssi if info else None

    def new_yale(self) -> yalexs_ble.lock.Lock:
        # One object per connection, as yalexs-ble's PushLock does: a used one keeps a
        # dropped connection's state, and the next key exchange fails (GATT error 133).
        return yalexs_ble.lock.Lock(lambda: self.device, self.key, self.slot, self.address, self.pushed)

    @property
    def connected(self) -> bool:
        return self.yale is not None and self.yale.is_connected

    async def settled(self) -> None:
        """Waits for background connects and disconnects to finish (after release())."""
        while self.tasks:
            await asyncio.gather(*self.tasks, return_exceptions=True)

    async def _connect(self) -> None:
        if self.connected:
            return
        await self._disconnect_now()  # whatever is left of a dropped connection
        self.device = await self.find()
        self.yale = self.new_yale()
        try:
            await self.yale.connect()
        except BaseException:  # cancelled too: don't leave a half-open connection
            await self._disconnect_now()
            raise

    async def _hold(self) -> None:
        while True:
            try:
                async with self.busy:
                    if not self.connected:
                        await self._connect()
                        log.info("lock connected, ready to unlock")
                    # Also the keep-alive, and the state shown on the call page.
                    lock, door = await self.yale.lock_status(), await self.yale.door_status()
                if self.status and self.status["status"] != "unlocking":
                    self._update(status="connected", lock=lock.name, door=door.name)
                delay = KEEP_ALIVE
            except Exception as e:  # Bluetooth failures come in many types
                log.warning("lock connection failed: %r; retrying", e)
                self._update(status="retrying")
                delay = RETRY
            await asyncio.sleep(delay)

    def _let_go(self) -> None:
        if self.holder:
            self.holder.cancel()
            self.holder = None
        self._spawn(self._disconnect())

    def _report(self, status: dict | None) -> None:
        self.status = status
        self.on_status(status)

    def _update(self, **changes: str) -> None:
        if self.status is not None:  # only during a call
            self._report({**self.status, **changes})

    async def _disconnect(self) -> None:
        async with self.busy:
            await self._disconnect_now()

    async def _disconnect_now(self) -> None:
        yale, self.yale = self.yale, None
        if yale:
            try:
                async with asyncio.timeout(5):
                    await yale.disconnect()
            except Exception as e:  # it's gone either way
                log.warning("lock disconnect failed: %r", e)

    def _spawn(self, coro: Coroutine) -> asyncio.Task:
        task = asyncio.create_task(coro)
        self.tasks.add(task)
        task.add_done_callback(self._done)
        return task

    def _done(self, task: asyncio.Task) -> None:
        self.tasks.discard(task)
        if not task.cancelled() and task.exception():
            log.error("lock task failed: %r", task.exception())
