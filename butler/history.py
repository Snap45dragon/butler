"""What happened at the door: each call's outcome and each unlock, with the phone's
name, kept in the data folder for the apps' history page. Names only, no audio or
images; the file is 0600 like the others there."""

import json
import logging
from datetime import UTC, datetime
from pathlib import Path

from .files import write_private

log = logging.getLogger("butler.history")
KEEP = 300


class History:
    def __init__(self, data: Path, keep: int = KEEP) -> None:
        data.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.file, self.keep = data / "history.json", keep
        try:
            self.events: list[dict] = json.loads(self.file.read_text()) if self.file.exists() else []
        except ValueError:
            log.error("history.json is damaged; starting a new history")
            self.events = []

    def add(self, kind: str, **fields: object) -> None:
        self.events = [*self.events, {"type": kind, "time": datetime.now(UTC).isoformat(), **fields}][-self.keep :]
        try:
            write_private(self.file, json.dumps(self.events, indent=1).encode())
        except OSError as e:  # the doorbell matters more than its history
            log.error("saving the history failed: %r", e)

    def recent(self, limit: int = 100) -> list[dict]:
        """Newest first."""
        return self.events[::-1][:limit]
