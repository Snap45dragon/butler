from urllib.parse import parse_qs, urlsplit

import pytest

from butler.pair import pairing_link


def test_pairing_link() -> None:
    link = urlsplit(pairing_link("butler.example.com", "t" * 32))
    assert (link.scheme, link.netloc) == ("butler", "pair")
    assert parse_qs(link.query) == {"host": ["butler.example.com"], "token": ["t" * 32]}


@pytest.mark.parametrize(
    "host, token", [("", "t" * 32), ("https://butler.example.com", "t" * 32), ("b.example", "short")]
)
def test_bad_settings(host: str, token: str) -> None:
    with pytest.raises(ValueError):
        pairing_link(host, token)
