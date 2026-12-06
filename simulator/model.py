from __future__ import annotations

import math
import random
from dataclasses import dataclass, field

UNITS = {
    "temperature": "°C",
    "humidity": "%",
    "pressure": "гПа",
    "co2": "ppm",
    "leak": "",
    "door": "",
    "motion": "",
    "soil_moisture": "%",
    "light": "лк",
    "battery": "%",
    "power": "Вт",
    "voltage": "В",
}

DIGITS = {
    "temperature": 1,
    "humidity": 1,
    "pressure": 1,
    "co2": 0,
    "leak": 0,
    "door": 0,
    "motion": 0,
    "soil_moisture": 1,
    "light": 0,
    "battery": 1,
    "power": 0,
    "voltage": 1,
}

LIMITS = {
    "temperature": (-40.0, 85.0),
    "humidity": (0.0, 100.0),
    "pressure": (870.0, 1085.0),
    "co2": (400.0, 5000.0),
    "leak": (0.0, 1.0),
    "door": (0.0, 1.0),
    "motion": (0.0, 1.0),
    "soil_moisture": (0.0, 100.0),
    "light": (0.0, 100000.0),
    "battery": (0.0, 100.0),
    "power": (0.0, 5000.0),
    "voltage": (0.0, 260.0),
}

BINARY = {"leak", "door", "motion"}

METRIC_TITLES = {
    "temperature": "Температура",
    "humidity": "Влажность",
    "pressure": "Давление",
    "co2": "CO₂",
    "leak": "Протечка",
    "door": "Дверь",
    "motion": "Движение",
    "soil_moisture": "Влажность почвы",
    "light": "Освещённость",
    "battery": "Заряд батареи",
    "power": "Мощность",
    "voltage": "Напряжение",
}

TEMPLATES = {
    "room": ("Комната", ["temperature", "humidity", "co2", "motion"]),
    "greenhouse": ("Теплица", ["temperature", "humidity", "soil_moisture", "light"]),
    "leak": ("Санузел / Протечка", ["leak", "temperature"]),
    "door": ("Входная дверь", ["door", "battery"]),
    "meter": ("Счётчик электроэнергии", ["power", "voltage"]),
    "weather": ("Метеостанция", ["temperature", "humidity", "pressure"]),
}

TEMPLATE_CONTROLS = {
    "room": ["outdoor_temp", "heater", "window_open", "people", "fan"],
    "greenhouse": ["outdoor_temp", "heater", "window_open", "watering", "daylight", "fan"],
    "leak": ["outdoor_temp", "heater", "leak"],
    "door": ["door_open", "battery_drain", "replace_battery"],
    "meter": ["kettle", "heater", "extra_load", "voltage_sag"],
    "weather": ["outdoor_temp", "daylight", "pressure_shift"],
}

HEATER_POWER = 1500.0
KETTLE_POWER = 2000.0
BASE_POWER = 45.0


@dataclass
class Conditions:
    outdoor_temp: float = 5.0
    heater: bool = False
    window_open: bool = False
    fan: bool = False
    people: int = 0
    watering: bool = False
    daylight: float = 60.0
    leak: bool = False
    door_open: bool = False
    battery_drain: float = 1.0
    kettle: bool = False
    extra_load: float = 0.0
    voltage_sag: float = 0.0
    pressure_shift: float = 0.0

    def to_dict(self) -> dict:
        return dict(self.__dict__)

    def load(self, data: dict) -> None:
        for key, value in data.items():
            if key in self.__dict__:
                setattr(self, key, type(self.__dict__[key])(value))


def clamp(value: float, lo: float, hi: float) -> float:
    return max(lo, min(hi, value))


@dataclass
class SensorModel:
    kind: str
    metrics: list[str]
    conditions: Conditions = field(default_factory=Conditions)
    manual: dict[str, float] = field(default_factory=dict)
    values: dict[str, float] = field(default_factory=dict)
    rng: random.Random = field(default_factory=random.Random)

    def __post_init__(self) -> None:
        for metric in self.metrics:
            self.values[metric] = self.target(metric)

    def set_manual(self, metric: str, value: float | None) -> None:
        if value is None:
            self.manual.pop(metric, None)
        else:
            lo, hi = LIMITS[metric]
            self.manual[metric] = clamp(float(value), lo, hi)

    def indoor_temperature(self) -> float:
        c = self.conditions
        if self.kind == "weather":
            return c.outdoor_temp + c.daylight / 100.0 * 2.0
        base = 22.0 if self.kind == "greenhouse" else 21.0
        k = 0.5 if self.kind == "greenhouse" else 0.25
        eq = base + (c.outdoor_temp - 10.0) * k
        if c.heater:
            eq += 7.0
        if self.kind == "greenhouse":
            eq += c.daylight / 100.0 * 6.0
        if self.kind == "room":
            eq += c.people * 0.4
        if c.window_open:
            eq += (c.outdoor_temp - eq) * 0.7
        return eq

    def power_total(self) -> float:
        c = self.conditions
        total = BASE_POWER + c.extra_load
        if c.heater:
            total += HEATER_POWER
        if c.kettle:
            total += KETTLE_POWER
        return total

    def target(self, metric: str) -> float:
        c = self.conditions
        if metric == "temperature":
            return self.indoor_temperature()
        if metric == "humidity":
            if self.kind == "weather":
                return 62.0 - c.daylight / 100.0 * 12.0 - max(0.0, c.outdoor_temp) * 0.3
            eq = 65.0 if self.kind == "greenhouse" else 40.0
            eq += c.people * 2.5
            if c.watering:
                eq += 15.0
            if c.leak:
                eq += 25.0
            if c.heater:
                eq -= 5.0
            if c.window_open:
                eq += (58.0 - eq) * 0.6
            if c.fan:
                eq -= 12.0
            return clamp(eq, 5.0, 99.0)
        if metric == "co2":
            eq = 430.0 + c.people * 350.0
            if c.window_open:
                eq = 420.0 + (eq - 420.0) * 0.2
            if c.fan:
                eq = 420.0 + (eq - 420.0) * 0.4
            return eq
        if metric == "pressure":
            return 1013.0 + c.pressure_shift
        if metric == "light":
            factor = 18000.0 if self.kind == "greenhouse" else 25000.0
            return c.daylight / 100.0 * factor
        if metric == "power":
            return self.power_total()
        if metric == "voltage":
            return 230.0 - self.power_total() / 3000.0 * 6.0 - c.voltage_sag
        if metric == "leak":
            return 1.0 if c.leak else 0.0
        if metric == "door":
            return 1.0 if c.door_open else 0.0
        if metric == "motion":
            return 1.0 if c.people > 0 else 0.0
        if metric == "soil_moisture":
            return self.values.get(metric, 35.0)
        if metric == "battery":
            return self.values.get(metric, 95.0)
        return self.values.get(metric, 0.0)

    TAU = {
        "temperature": 20.0,
        "humidity": 15.0,
        "co2": 12.0,
        "pressure": 15.0,
        "light": 3.0,
        "power": 1.5,
        "voltage": 1.0,
    }

    NOISE = {
        "temperature": 0.05,
        "humidity": 0.25,
        "co2": 6.0,
        "pressure": 0.15,
        "light": 25.0,
        "power": 6.0,
        "voltage": 0.4,
        "soil_moisture": 0.05,
        "battery": 0.0,
    }

    def step(self, dt: float) -> None:
        c = self.conditions
        for metric in self.metrics:
            if metric in self.manual:
                self.values[metric] = self.manual[metric]
                continue
            lo, hi = LIMITS[metric]
            cur = self.values[metric]
            if metric in BINARY:
                self.values[metric] = self.target(metric)
            elif metric == "soil_moisture":
                if c.watering:
                    cur += 2.5 * dt
                else:
                    cur -= 0.15 * dt * (1.0 + max(0.0, self.indoor_temperature() - 15.0) / 15.0)
                self.values[metric] = clamp(cur, lo, hi)
            elif metric == "battery":
                cur -= 0.02 * c.battery_drain * dt
                self.values[metric] = clamp(cur, lo, hi)
            else:
                tau = self.TAU.get(metric, 10.0)
                cur += (self.target(metric) - cur) * (1.0 - math.exp(-dt / tau))
                self.values[metric] = clamp(cur, lo, hi)

    def replace_battery(self) -> None:
        if "battery" in self.values and "battery" not in self.manual:
            self.values["battery"] = 100.0

    def reading(self, metric: str) -> float | int:
        value = self.manual.get(metric, self.values[metric])
        lo, hi = LIMITS[metric]
        if metric in BINARY:
                return 1 if value >= 0.5 else 0
        if metric not in self.manual:
            value += self.rng.gauss(0.0, self.NOISE.get(metric, 0.0))
        digits = DIGITS[metric]
        value = clamp(value, lo, hi)
        return round(value, digits) if digits else int(round(value))

    def readings(self) -> dict[str, float | int]:
        return {m: self.reading(m) for m in self.metrics}
