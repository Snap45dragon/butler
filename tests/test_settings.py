import pathlib

import pytest

from butler.settings import read_settings


def test_read_settings(tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch) -> None:
    f = tmp_path / "secrets.env"
    f.write_text('# note\nBUTLER_LOCK_SLOT=1\nPROXY_FRIENDLY_NAME="Basement Proxy"\nBUTLER_LOCK_KEY=aa\n\n')
    monkeypatch.setenv("BUTLER_LOCK_KEY", "bb")
    s = read_settings(f)
    assert s["BUTLER_LOCK_SLOT"] == "1"
    assert s["PROXY_FRIENDLY_NAME"] == "Basement Proxy"
    assert s["BUTLER_LOCK_KEY"] == "bb"  # the environment wins
    assert "# note" not in s


def test_read_settings_without_file(tmp_path: pathlib.Path) -> None:
    assert "BUTLER_LOCK_KEY" not in read_settings(tmp_path / "missing.env")
