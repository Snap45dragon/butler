"""The Yale lock, unlocked over Bluetooth through an ESPHome Bluetooth proxy.

This is what Home Assistant does behind the scenes: its Yale Access Bluetooth
integration uses the yalexs-ble library, and its ESPHome integration relays
Bluetooth through the proxy with bleak-esphome. Here the same two libraries
run without Home Assistant.

The lock needs its offline key and slot, which Home Assistant keeps in
.storage/core.config_entries (the yalexs_ble entry's "key" and "slot").
"""

import asyncio
import logging
from collections.abc import Callable

import habluetooth
import yalexs_ble.lock
from bleak.backends.device import BLEDevice
from bleak_esphome import APIConnectionManager
from habluetooth.usage import HaBleakClientWithServiceCache, install_multiple_bleak_catcher
from yalexs_ble import PushLock

log = logging.getLogger("butler.lock")


class Lock:
    def __init__(self, proxy_host: str, proxy_key: str | None, address: str, key: str, slot: int) -> None:
        self.proxy = APIConnectionManager({"address": proxy_host, "noise_psk": proxy_key or None})
        self.address = address
        self.lock = PushLock(address=address, key=key, key_index=slot)
        self.busy = asyncio.Lock()  # one unlock at a time
        self.stop_lock: Callable[[], None] | None = None

    async def start(self) -> None:
        """Connects to the proxy, which then reports the Bluetooth devices it hears."""
        await habluetooth.BluetoothManager().async_setup()
        # Make bleak connect through the proxy rather than a local adapter, as Home
        # Assistant does. yalexs-ble imported the client class by name, so swap it too.
        install_multiple_bleak_catcher()
        yalexs_ble.lock.BleakClientWithServiceCache = HaBleakClientWithServiceCache
        await self.proxy.start()
        log.info("Bluetooth proxy connected")
        # yalexs-ble refuses lock commands until start() has run, as Home Assistant does.
        self.stop_lock = await self.lock.start()

    async def stop(self) -> None:
        if self.stop_lock:
            self.stop_lock()
        await self.proxy.stop()

    async def unlock(self) -> None:
        async with self.busy, asyncio.timeout(60):
            self.lock.set_ble_device(await self.find())
            await self.lock.unlock()
        log.info("unlocked")

    async def find(self) -> BLEDevice:
        # The proxy reports the advertisements it hears. The lock sends one every few
        # seconds, but at a weak signal many are lost, so wait up to 30 s.
        for _ in range(60):
            if device := habluetooth.get_manager().async_ble_device_from_address(self.address, True):
                return device
            await asyncio.sleep(0.5)
        raise LookupError("the lock is not in range of the Bluetooth proxy")

    def signal(self) -> int | None:
        """The lock's last signal strength at the proxy in dBm, or None if not heard."""
        info = habluetooth.get_manager().async_last_service_info(self.address, True)
        return info.rssi if info else None
