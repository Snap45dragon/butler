import datetime
from pathlib import Path

import pytest
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.x509.oid import NameOID

from butler.__main__ import Certificate, parse_args

DOOR = ["--door", "192.0.2.10:5065", "--local-ip", "192.0.2.20"]


@pytest.fixture(autouse=True)
def token(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("BUTLER_WEB_TOKEN", "t" * 32)


@pytest.mark.parametrize("value", [None, "short"])
def test_the_pairing_token_is_needed(value: str | None, monkeypatch: pytest.MonkeyPatch) -> None:
    if value is None:
        monkeypatch.delenv("BUTLER_WEB_TOKEN")
    else:
        monkeypatch.setenv("BUTLER_WEB_TOKEN", value)
    with pytest.raises(SystemExit):
        parse_args(DOOR)


@pytest.mark.parametrize(
    "argv",
    [
        [],
        ["--door", "192.0.2.10", "--local-ip", "192.0.2.20"],
        ["--door", "192.0.2.10:5065", "--local-ip", "butler.local"],
        [*DOOR, "--tls-cert", "c.pem"],
    ],
)
def test_bad_args(argv: list[str], monkeypatch: pytest.MonkeyPatch) -> None:
    for k in ("BUTLER_DOOR", "BUTLER_LOCAL_IP", "BUTLER_DATA"):
        monkeypatch.delenv(k, raising=False)
    with pytest.raises(SystemExit):
        parse_args(argv)


def test_args_from_the_environment(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("BUTLER_DOOR", "192.0.2.10:5065")
    monkeypatch.setenv("BUTLER_LOCAL_IP", "192.0.2.20")
    a = parse_args([])
    assert (a.doors[0].station, a.local_ip, a.listen) == ("192.0.2.10:5065", "192.0.2.20", "127.0.0.1:8080")
    assert a.data is None
    monkeypatch.setenv("BUTLER_DATA", "/var/lib/butler")
    assert parse_args([]).data == Path("/var/lib/butler")


def test_more_doors_come_from_the_environment(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("BUTLER_DOOR_2", "192.0.2.11:5065")
    monkeypatch.setenv("BUTLER_DOOR_2_NAME", "Basement")
    a = parse_args(DOOR)
    assert [(d.id, d.name, d.station) for d in a.doors] == [
        ("1", "Front door", "192.0.2.10:5065"),
        ("2", "Basement", "192.0.2.11:5065"),
    ]


def test_bad_door_settings_stop_butler(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("BUTLER_LOCK_ADDRESS", "AA:BB:CC:DD:EE:FF")  # without the rest
    with pytest.raises(SystemExit):
        parse_args(DOOR)


def write_cert(folder: Path, name: str) -> tuple[Path, Path]:
    key = ec.generate_private_key(ec.SECP256R1())
    subject = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, name)])
    now = datetime.datetime.now(datetime.UTC)
    cert = (
        x509.CertificateBuilder()
        .subject_name(subject)
        .issuer_name(subject)
        .public_key(key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now)
        .not_valid_after(now + datetime.timedelta(days=1))
        .sign(key, hashes.SHA256())
    )
    (c := folder / "cert.pem").write_bytes(cert.public_bytes(serialization.Encoding.PEM))
    (k := folder / "key.pem").write_bytes(
        key.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.PKCS8, serialization.NoEncryption())
    )
    return c, k


def test_certificate_reload(tmp_path: Path) -> None:
    cert, key = write_cert(tmp_path, "old.test")
    c = Certificate(cert, key)
    first = c.current
    c.check()
    assert c.current is first  # unchanged files: nothing reloaded

    cert.write_text("not a certificate")  # a bad renewal keeps the old one serving
    c.check()
    assert c.current is first

    write_cert(tmp_path, "new.test")
    c.check()
    assert c.current is not first


def test_ringing_needs_a_data_folder(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("BUTLER_DATA", raising=False)
    monkeypatch.setenv("BUTLER_FCM_ACCOUNT", "e30=")
    with pytest.raises(SystemExit):
        parse_args(DOOR)
    assert parse_args([*DOOR, "--data", "/var/lib/butler"]).data == Path("/var/lib/butler")
