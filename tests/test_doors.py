import pytest

from butler.doors import CameraSettings, LockSettings, read, var

LOCK = {
    "BUTLER_PROXY_HOST": "192.0.2.30",
    "BUTLER_PROXY_KEY": "k1",
    "BUTLER_LOCK_ADDRESS": "AA:BB:CC:DD:EE:01",
    "BUTLER_LOCK_KEY": "00" * 16,
    "BUTLER_LOCK_SLOT": "1",
}
LOCK_2 = {
    "BUTLER_PROXY_2_HOST": "192.0.2.31",
    "BUTLER_LOCK_2_ADDRESS": "AA:BB:CC:DD:EE:02",
    "BUTLER_LOCK_2_KEY": "11" * 16,
    "BUTLER_LOCK_2_SLOT": "2",
}


@pytest.mark.parametrize(
    "n, name, expected",
    [(1, "DOOR", "BUTLER_DOOR"), (2, "DOOR_NAME", "BUTLER_DOOR_2_NAME"), (2, "LOCK_ADDRESS", "BUTLER_LOCK_2_ADDRESS")],
)
def test_names(n: int, name: str, expected: str) -> None:
    assert var(n, name) == expected


def test_one_door_without_a_lock() -> None:
    [door] = read({"BUTLER_DOOR": "192.0.2.10:5065"})
    assert (door.id, door.name, door.station, door.lock) == ("1", "Front door", "192.0.2.10:5065", None)


def test_two_doors_each_with_a_lock_and_proxy() -> None:
    s = {
        "BUTLER_DOOR_NAME": "Ground floor",
        "BUTLER_DOOR_2": "192.0.2.11:5065",
        "BUTLER_DOOR_2_NAME": "Basement",
        **LOCK,
        **LOCK_2,
    }
    first, second = read(s, "192.0.2.10:5065")
    assert first.name == "Ground floor"
    assert first.lock == LockSettings("192.0.2.30", "k1", "AA:BB:CC:DD:EE:01", "00" * 16, 1)
    assert (second.id, second.name, second.station) == ("2", "Basement", "192.0.2.11:5065")
    # The second proxy shares the first one's key unless it has its own.
    assert second.lock == LockSettings("192.0.2.31", "k1", "AA:BB:CC:DD:EE:02", "11" * 16, 2)
    assert read(s | {"BUTLER_PROXY_2_KEY": "k2"}, "192.0.2.10:5065")[1].lock.proxy_key == "k2"


def test_buttons_are_named_for_every_door() -> None:
    s = {"BUTLER_DOOR_2": "192.0.2.11:5065", "BUTLER_BUTTONS": "Ground floor, First floor,Second floor ,Third floor"}
    first, second = read(s, "192.0.2.10:5065")
    assert first.buttons == second.buttons == ("Ground floor", "First floor", "Second floor", "Third floor")
    assert read({"BUTLER_DOOR": "192.0.2.10:5065"})[0].buttons == ()


def test_the_proxy_alone_sets_up_no_lock() -> None:
    assert read({"BUTLER_DOOR": "192.0.2.10:5065", "BUTLER_PROXY_HOST": "192.0.2.30"})[0].lock is None


@pytest.mark.parametrize(
    "settings, message",
    [
        ({}, "--door"),
        ({"BUTLER_DOOR": "192.0.2.10"}, "host:port"),
        ({"BUTLER_DOOR": "192.0.2.10:5065", "BUTLER_LOCK_ADDRESS": "AA"}, "BUTLER_LOCK_KEY"),
        ({"BUTLER_DOOR": "192.0.2.10:5065", **LOCK, "BUTLER_LOCK_SLOT": "one"}, "must be a number"),
        ({"BUTLER_DOOR": "192.0.2.10:5065", "BUTLER_DOOR_3": "192.0.2.12:5065"}, "number the doors"),
        (
            {
                "BUTLER_DOOR": "192.0.2.10:5065",
                "BUTLER_DOOR_2": "192.0.2.11:5065",
                **LOCK,
                **LOCK_2,
                "BUTLER_PROXY_2_HOST": "192.0.2.30",
            },
            "its own Bluetooth proxy",
        ),
        (
            {"BUTLER_DOOR": "192.0.2.10:5065", "BUTLER_DOOR_2": "192.0.2.11:5065", "BUTLER_DOOR_2_NAME": "Front door"},
            "its own name",
        ),
        ({"BUTLER_DOOR": "192.0.2.10:5065", "BUTLER_BUTTONS": "a,b,c,d,e"}, "up to 4"),
        ({"BUTLER_DOOR": "192.0.2.10:5065", "BUTLER_BUTTONS": "Ground floor,,First floor"}, "empty"),
        ({"BUTLER_DOOR": "192.0.2.10:5065", "BUTLER_BUTTONS": "x" * 41}, "40 characters"),
    ],
)
def test_bad_settings(settings: dict, message: str) -> None:
    with pytest.raises(ValueError, match=message):
        read(settings)


def test_each_door_can_have_a_camera_login() -> None:
    s = {
        "BUTLER_DOOR": "192.0.2.10:5065",
        "BUTLER_CAMERA_USER": "viewer",
        "BUTLER_CAMERA_PASSWORD": "pw",
        "BUTLER_DOOR_2": "192.0.2.11:5065",
        "BUTLER_DOOR_2_NAME": "Basement",
    }
    first, second = read(s)
    assert first.camera == CameraSettings("192.0.2.10", "viewer", "pw") and second.camera is None


def test_a_camera_login_needs_both_parts() -> None:
    with pytest.raises(ValueError, match="BUTLER_CAMERA_PASSWORD"):
        read({"BUTLER_DOOR": "192.0.2.10:5065", "BUTLER_CAMERA_USER": "viewer"})
