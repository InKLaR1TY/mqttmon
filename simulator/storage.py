from __future__ import annotations

import json
from pathlib import Path

from device import DeviceConfig
from model import Conditions

STORE_PATH = Path(__file__).resolve().parent / "simulator_devices.json"


def load_devices(path: Path = STORE_PATH) -> list[tuple[DeviceConfig, dict]]:
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return []
    result = []
    for item in data.get("devices", []):
        try:
            cfg = DeviceConfig.from_dict(item["config"])
        except (KeyError, TypeError):
            continue
        result.append((cfg, item.get("conditions", {})))
    return result


def save_devices(devices, path: Path = STORE_PATH) -> None:
    items = []
    for device in devices:
        with device.lock:
            conditions = device.model.conditions.to_dict()
        items.append({"config": device.cfg.to_dict(with_password=True), "conditions": conditions})
    path.write_text(json.dumps({"devices": items}, ensure_ascii=False, indent=2), encoding="utf-8")


def apply_conditions(device, saved: dict) -> None:
    conditions = Conditions()
    conditions.load(saved)
    device.model.conditions = conditions
    for metric in device.metrics:
        device.model.values[metric] = device.model.target(metric)
