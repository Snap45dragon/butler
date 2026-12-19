import subprocess
from pathlib import Path

SCRIPT = Path(__file__).parent.parent / "deploy" / "apply-secrets"


def test_every_doors_settings_reach_butler(tmp_path: Path) -> None:
    env = "\n".join(
        [
            "BUTLER_DOOR=192.0.2.10:5065",
            "BUTLER_LOCAL_IP=192.0.2.2",
            "BUTLER_WEB_TOKEN=t",
            "BUTLER_DOOR_2=192.0.2.11:5065",
            "BUTLER_CAMERA_2_USER=viewer",
            "CLOUDFLARE_API_TOKEN=cf",
            "PROXY_NAME=not-for-butler",
        ]
    )
    subprocess.run(
        ["sh", SCRIPT], input=env, text=True, check=True, env={"BUTLER_ETC": str(tmp_path), "PATH": "/usr/bin:/bin"}
    )
    installed = (tmp_path / "secrets.env").read_text().splitlines()
    assert "BUTLER_DOOR_2=192.0.2.11:5065" in installed and "BUTLER_CAMERA_2_USER=viewer" in installed
    assert not any(line.startswith(("CLOUDFLARE", "PROXY")) for line in installed)
