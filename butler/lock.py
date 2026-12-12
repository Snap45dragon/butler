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

import habluetooth
from bleak.backends.device import BLEDevice
from bleak_esphome import APIConnectionManager
from yalexs_ble import PushLock

log = logging.getLogger("butler.lock")


class Lock:
    def __init__(self, proxy_host: str, proxy_key: str | None, address: str, key: str, slot: int) -> None:
        self.proxy = APIConnectionManager({"address": proxy_host, "noise_psk": proxy_key or None})
        self.address = address
        self.lock = PushLock(address=address, key=key, key_index=slot)
        self.busy = asyncio.Lock()  # one unlock at a time

    async def start(self) -> None:
        """Connects to the proxy, which then reports the Bluetooth devices it hears."""
        await habluetooth.BluetoothManager().async_setup()
        await self.proxy.start()
        log.info("Bluetooth proxy connected")

    async def stop(self) -> None:
        await self.proxy.stop()

    async def unlock(self) -> None:
        async with self.busy, asyncio.timeout(30):
            self.lock.set_ble_device(await self._find())
            await self.lock.unlock()
        log.info("unlocked")

    async def _find(self) -> BLEDevice:
        # The proxy reports the advertisements it hears; the lock sends one
        # every few seconds, so wait up to 10 s for it to have been heard.
        for _ in range(20):
            if device := habluetooth.get_manager().async_ble_device_from_address(self.address, True):
                return device
            await asyncio.sleep(0.5)
        raise LookupError("the lock is not in range of the Bluetooth proxy")
