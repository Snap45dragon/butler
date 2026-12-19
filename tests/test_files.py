from pathlib import Path

from butler.files import write_private


def test_write_private_replaces_the_file_owner_only(tmp_path: Path) -> None:
    f = tmp_path / "phones.json"
    f.write_text("old")
    write_private(f, b"new")
    assert f.read_bytes() == b"new"
    assert f.stat().st_mode & 0o777 == 0o600
    assert [p.name for p in tmp_path.iterdir()] == ["phones.json"]  # no .tmp left behind
