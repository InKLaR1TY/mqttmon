#!/usr/bin/env python3
"""Эмулятор IoT-датчиков для MQTT-брокера mqttmon.

Каждое эмулируемое устройство — отдельное MQTT-подключение (client id
``emu-<место>``), которое публикует показания своих датчиков в топики
``<prefix>/<место>/<датчик>`` в формате JSON::

    {"value": 22.4, "unit": "°C", "ts": 1767225600.123}

Статус устройства публикуется в ``<prefix>/<место>/status`` как retained
«online», а через Last Will брокер сам публикует «offline», если связь
оборвалась. Значения меняются правдоподобно: суточный цикл температуры,
случайное блуждание влажности, редкие протечки и открытия дверей.

Пример:
    python sensor_emulator.py --host localhost --username sensors --password secret
"""
from __future__ import annotations

import argparse
import json
import logging
import math
import os
import random
import signal
import ssl
import sys
import threading
import time
from dataclasses import dataclass, field

import paho.mqtt.client as mqtt

log = logging.getLogger("emulator")


# ---------------------------------------------------------------- sensor models


@dataclass
class Sensor:
    """Base class: produces the next value of a measured quantity."""

    name: str
    unit: str
    digits: int = 1

    def next(self, t: float) -> float | bool:  # pragma: no cover - abstract
        raise NotImplementedError


@dataclass
class DailyCycle(Sensor):
    """Value following a 24 h sine wave plus noise (temperature, light)."""

    mean: float = 21.0
    amplitude: float = 2.0
    noise: float = 0.15
    phase_h: float = 15.0  # hour of the daily maximum
    lo: float = -math.inf
    hi: float = math.inf

    def next(self, t: float) -> float:
        hour = (t / 3600.0) % 24
        v = self.mean + self.amplitude * math.cos((hour - self.phase_h) / 24 * 2 * math.pi)
        v += random.gauss(0, self.noise)
        return round(min(self.hi, max(self.lo, v)), self.digits)


@dataclass
class RandomWalk(Sensor):
    """Mean-reverting random walk (humidity, pressure, CO2, soil moisture)."""

    start: float = 50.0
    step: float = 0.5
    lo: float = 0.0
    hi: float = 100.0
    revert: float = 0.02
    value: float | None = None

    def next(self, t: float) -> float:
        if self.value is None:
            self.value = self.start
        self.value += random.gauss(0, self.step) + (self.start - self.value) * self.revert
        self.value = min(self.hi, max(self.lo, self.value))
        return round(self.value, self.digits)


@dataclass
class Event(Sensor):
    """Binary sensor that switches on with probability p_on and stays on
    for a while (leak, door, motion)."""

    p_on: float = 0.01
    hold: int = 5
    state: bool = False
    left: int = 0

    def next(self, t: float) -> bool:
        if self.state:
            self.left -= 1
            if self.left <= 0:
                self.state = False
        elif random.random() < self.p_on:
            self.state, self.left = True, self.hold
        return self.state


@dataclass
class Battery(Sensor):
    """Slowly discharging battery, %."""

    level: float = field(default_factory=lambda: random.uniform(60, 100))

    def next(self, t: float) -> float:
        self.level = max(0.0, self.level - random.uniform(0, 0.01))
        return round(self.level, 1)


def room_profile(kind: str) -> list[Sensor]:
    """Sensor set of a device by its kind."""
    if kind == "room":
        return [
            DailyCycle("temperature", "°C", mean=random.uniform(20, 23), amplitude=1.5),
            RandomWalk("humidity", "%", start=random.uniform(35, 55), step=0.4, lo=10, hi=95),
            RandomWalk("co2", "ppm", start=random.uniform(500, 800), step=15, lo=400, hi=3000, digits=0),
            Event("motion", "", p_on=0.05, hold=3),
            Battery("battery", "%"),
        ]
    if kind == "kitchen":
        return [
            DailyCycle("temperature", "°C", mean=23, amplitude=2.5, noise=0.3),
            RandomWalk("humidity", "%", start=55, step=0.8, lo=20, hi=95),
            Event("leak", "", p_on=0.003, hold=10),
            Battery("battery", "%"),
        ]
    if kind == "outdoor":
        return [
            DailyCycle("temperature", "°C", mean=random.uniform(-2, 12), amplitude=5, noise=0.2),
            RandomWalk("humidity", "%", start=75, step=1.0, lo=20, hi=100),
            RandomWalk("pressure", "hPa", start=1013, step=0.3, lo=960, hi=1060),
            DailyCycle("light", "lx", mean=8000, amplitude=8000, noise=200, phase_h=13, lo=0, digits=0),
        ]
    if kind == "greenhouse":
        return [
            DailyCycle("temperature", "°C", mean=26, amplitude=4, noise=0.25),
            RandomWalk("humidity", "%", start=70, step=0.6, lo=30, hi=100),
            RandomWalk("soil_moisture", "%", start=45, step=0.3, lo=5, hi=90),
            DailyCycle("light", "lx", mean=15000, amplitude=15000, noise=300, phase_h=13, lo=0, digits=0),
        ]
    if kind == "entrance":
        return [
            Event("door", "", p_on=0.03, hold=4),
            DailyCycle("temperature", "°C", mean=18, amplitude=2),
        ]
    if kind == "storage":
        return [
            DailyCycle("temperature", "°C", mean=4, amplitude=0.5, noise=0.1),
            RandomWalk("humidity", "%", start=60, step=0.3, lo=30, hi=95),
            Event("door", "", p_on=0.01, hold=6),
        ]
    raise ValueError(f"unknown device kind {kind!r}")


DEFAULT_DEVICES = [
    ("living_room", "room"),
    ("bedroom", "room"),
    ("kitchen", "kitchen"),
    ("outdoor", "outdoor"),
    ("greenhouse", "greenhouse"),
    ("entrance", "entrance"),
    ("cold_storage", "storage"),
]
KINDS = ["room", "kitchen", "outdoor", "greenhouse", "entrance", "storage"]


# ---------------------------------------------------------------- device


class Device:
    """One emulated device = one MQTT connection."""

    def __init__(self, args: argparse.Namespace, place: str, kind: str):
        self.args = args
        self.place = place
        self.sensors = room_profile(kind)
        self.base = f"{args.prefix}/{place}"
        self.status_topic = f"{self.base}/status"
        self.connected = threading.Event()
        self.sent = 0
        cid = f"{args.client_prefix}{place}"
        self.client = mqtt.Client(mqtt.CallbackAPIVersion.VERSION2, client_id=cid, clean_session=True, protocol=mqtt.MQTTv311)
        if args.username:
            self.client.username_pw_set(args.username, args.password)
        if args.tls:
            ctx = ssl.create_default_context(cafile=args.ca or None)
            if args.insecure:
                ctx.check_hostname = False
                ctx.verify_mode = ssl.CERT_NONE
            self.client.tls_set_context(ctx)
        # Last Will: the broker publishes "offline" if this device vanishes.
        self.client.will_set(self.status_topic, "offline", qos=1, retain=True)
        self.client.reconnect_delay_set(min_delay=1, max_delay=30)
        self.client.on_connect = self.on_connect
        self.client.on_disconnect = self.on_disconnect

    def on_connect(self, client, userdata, flags, reason_code, properties):
        if reason_code.is_failure:
            log.error("%s: connection refused: %s", self.place, reason_code)
            return
        log.info("%s: connected", self.place)
        client.publish(self.status_topic, "online", qos=1, retain=True)
        self.connected.set()

    def on_disconnect(self, client, userdata, flags, reason_code, properties):
        self.connected.clear()
        if reason_code != 0:
            log.warning("%s: disconnected (%s), reconnecting", self.place, reason_code)

    def start(self):
        self.client.connect_async(self.args.host, self.args.port, keepalive=self.args.keepalive)
        self.client.loop_start()

    def publish_all(self, t: float):
        if not self.connected.is_set():
            return
        for s in self.sensors:
            v = s.next(t)
            payload = {"value": v, "ts": round(t, 3)}
            if s.unit:
                payload["unit"] = s.unit
            self.client.publish(f"{self.base}/{s.name}", json.dumps(payload, ensure_ascii=False), qos=self.args.qos, retain=self.args.retain)
            self.sent += 1

    def stop(self):
        # Graceful shutdown: say "offline" ourselves, then DISCONNECT (the
        # will is not published on a clean disconnect).
        if self.connected.is_set():
            self.client.publish(self.status_topic, "offline", qos=1, retain=True).wait_for_publish(2)
        self.client.disconnect()
        self.client.loop_stop()


# ---------------------------------------------------------------- main


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    env = os.environ.get
    p = argparse.ArgumentParser(description="Эмулятор MQTT-датчиков")
    p.add_argument("--host", default=env("MQTT_HOST", "localhost"))
    p.add_argument("--port", type=int, default=int(env("MQTT_PORT", "1883")))
    p.add_argument("--username", default=env("MQTT_USERNAME", ""))
    p.add_argument("--password", default=env("MQTT_PASSWORD", ""))
    p.add_argument("--tls", action="store_true", default=env("MQTT_TLS", "") in ("1", "true"))
    p.add_argument("--ca", default=env("MQTT_CA", ""), help="CA certificate for TLS")
    p.add_argument("--insecure", action="store_true", default=env("MQTT_INSECURE", "") in ("1", "true"), help="do not verify the TLS certificate")
    p.add_argument("--prefix", default=env("EMU_PREFIX", "sensors"), help="topic prefix")
    p.add_argument("--client-prefix", default=env("EMU_CLIENT_PREFIX", "emu-"))
    p.add_argument("--devices", type=int, default=int(env("EMU_DEVICES", "0")), help="number of devices (0 = default set of 7)")
    p.add_argument("--interval", type=float, default=float(env("EMU_INTERVAL", "2")), help="seconds between readings")
    p.add_argument("--qos", type=int, choices=(0, 1), default=int(env("EMU_QOS", "0")))
    p.add_argument("--retain", action="store_true", default=env("EMU_RETAIN", "") in ("1", "true"))
    p.add_argument("--keepalive", type=int, default=30)
    p.add_argument("--duration", type=float, default=float(env("EMU_DURATION", "0")), help="stop after N seconds (0 = forever)")
    p.add_argument("--seed", type=int, default=None)
    p.add_argument("-v", "--verbose", action="store_true")
    return p.parse_args(argv)


def build_devices(args: argparse.Namespace) -> list[Device]:
    if args.devices <= 0:
        plan = DEFAULT_DEVICES
    else:
        plan = [(f"device_{i:04d}", KINDS[i % len(KINDS)]) for i in range(args.devices)]
    return [Device(args, place, kind) for place, kind in plan]


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    logging.basicConfig(level=logging.DEBUG if args.verbose else logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    if args.seed is not None:
        random.seed(args.seed)
    devices = build_devices(args)
    log.info("starting %d devices -> %s:%d every %.1fs", len(devices), args.host, args.port, args.interval)
    for d in devices:
        d.start()
    stop = threading.Event()
    signal.signal(signal.SIGTERM, lambda *_: stop.set())
    signal.signal(signal.SIGINT, lambda *_: stop.set())
    started = time.time()
    next_tick = started
    last_report = started
    while not stop.is_set():
        now = time.time()
        for d in devices:
            d.publish_all(now)
        if now - last_report >= 30:
            online = sum(d.connected.is_set() for d in devices)
            log.info("online %d/%d devices, %d readings published", online, len(devices), sum(d.sent for d in devices))
            last_report = now
        if args.duration and now - started >= args.duration:
            break
        next_tick += args.interval
        stop.wait(max(0.0, next_tick - time.time()))
    log.info("stopping")
    for d in devices:
        d.stop()
    return 0


if __name__ == "__main__":
    sys.exit(main())
