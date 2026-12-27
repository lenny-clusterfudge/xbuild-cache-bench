import numpy as np
import pytest
from fastapi.testclient import TestClient

from service import app, revision

client = TestClient(app)


@pytest.mark.parametrize("cycles", range(1, 33))
def test_spectrum(cycles):
    t = np.arange(8192)
    rng = np.random.default_rng(cycles)
    signal = np.sin(2 * np.pi * cycles * t / 256) + rng.normal(0, 0.05, len(t))
    response = client.post("/analyse", json={"samples": signal.tolist()})
    assert response.status_code == 200
    data = response.json()
    assert data["frequency"] == cycles / 256
    assert data["revision"] == revision
    assert data["lag_one"] > 0.65
    assert data["score"] > 0.97


def test_short_series():
    assert client.post("/analyse", json={"samples": [1]}).status_code == 422
