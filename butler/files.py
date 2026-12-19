"""Files in the data folder: phones' push tokens and the history."""

import os
from pathlib import Path


def write_private(path: Path, data: bytes) -> None:
    """Atomic, and never readable by others."""
    tmp = path.with_suffix(".tmp")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "wb") as f:
        f.write(data)
    os.replace(tmp, path)
