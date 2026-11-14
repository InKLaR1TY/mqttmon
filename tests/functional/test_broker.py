"""Functional black-box tests of a running mqttmon container.

They use the reference Python client paho-mqtt (not our own Go client), so
they also check interoperability with a third-party MQTT implementation,
plus the REST / WebSocket API with plain HTTP.

Environment:
    MQTT_HOST, MQTT_PORT, HTTP_URL, ADMIN_PASSWORD, DEVICE_USER, DEVICE_PASSWORD
"""
from __future__ import annotations

import json
import os
import queue
import socket
import struct
import time
import uuid

import paho.mqtt.client as mqtt
import pytest
import requests
import websocket  # websocket-client

HOST = os.environ.get("MQTT_HOST", "localhost")
PORT = int(os.environ.get("MQTT_PORT", "1883"))
HTTP = os.environ.get("HTTP_URL", "http://localhost:8080")
ADMIN_PW = os.environ["ADMIN_PASSWORD"]
DEV_USER = os.environ.get("DEVICE_USER", "sensors")
DEV_PW = os.environ["DEVICE_PASSWORD"]
CSRF = {"X-Requested-With": "mqttmon"}


def uid(prefix="t"):
    return f"{prefix}-{uuid.uuid4().hex[:8]}"


class Client:
    """paho wrapper that records received messages and connection results."""

    def __init__(self, client_id=None, user="admin", password=None, clean=True, will=None, protocol=mqtt.MQTTv311):
        self.messages: queue.Queue = queue.Queue()
        self.rc = None
        self.connected = queue.Queue()
        self.disconnected = queue.Queue()
        kw = {} if protocol == mqtt.MQTTv5 else {"clean_session": clean}
        self.c = mqtt.Client(mqtt.CallbackAPIVersion.VERSION2, client_id=client_id or uid(), protocol=protocol, **kw)
        if user:
            self.c.username_pw_set(user, ADMIN_PW if password is None and user == "admin" else password)
        if will:
            self.c.will_set(*will)
        self.c.on_connect = lambda c, u, f, rc, p: self.connected.put((rc, f.session_present))
        self.c.on_message = lambda c, u, m: self.messages.put(m)
        self.c.on_disconnect = lambda c, u, f, rc, p: self.disconnected.put(rc)

    def connect(self, expect_ok=True, keepalive=30):
        self.c.connect(HOST, PORT, keepalive=keepalive)
        self.c.loop_start()
        rc, sp = self.connected.get(timeout=5)
        self.rc = rc
        if expect_ok:
            assert not rc.is_failure, f"connect failed: {rc}"
        return rc, sp

    def sub(self, topic, qos=1):
        res = queue.Queue()
        self.c.on_subscribe = lambda c, u, mid, rcs, p: res.put(rcs)
        self.c.subscribe(topic, qos)
        return res.get(timeout=5)

    def pub(self, topic, payload, qos=1, retain=False):
        info = self.c.publish(topic, payload, qos=qos, retain=retain)
        info.wait_for_publish(5)
        return info

    def expect(self, topic, payload, timeout=5):
        m = self.messages.get(timeout=timeout)
        assert m.topic == topic, (m.topic, m.payload)
        assert m.payload == (payload.encode() if isinstance(payload, str) else payload)
        return m

    def nothing(self, wait=0.5):
        with pytest.raises(queue.Empty):
            m = self.messages.get(timeout=wait)
            print("unexpected", m.topic, m.payload)

    def stop(self, graceful=True):
        if graceful:
            self.c.disconnect()
        else:
            # Simulate a network failure: close the socket under paho.
            self.c.socket().close()
        self.c.loop_stop()


# ---------------------------------------------------------------- MQTT


def test_pub_sub_qos_and_wildcards():
    s = Client()
    s.connect()
    granted = s.sub("ft/+/temperature", qos=2)
    assert granted[0].value == 1, "QoS 2 must be downgraded to 1"
    p = Client()
    p.connect()
    p.pub("ft/kitchen/temperature", "21.5", qos=1)
    m = s.expect("ft/kitchen/temperature", "21.5")
    assert m.qos == 1 and not m.retain
    p.pub("ft/kitchen/humidity", "40", qos=0)
    s.nothing()
    p.pub("ft/a/b/temperature", "x", qos=0)  # + matches exactly one level
    s.nothing()
    s.stop(); p.stop()


def test_qos2_publish_is_accepted():
    s = Client(); s.connect(); s.sub("ft/q2", 1)
    p = Client(); p.connect()
    info = p.pub("ft/q2", "exactly-once", qos=2)
    assert info.is_published()
    m = s.expect("ft/q2", "exactly-once")
    assert m.qos == 1
    s.nothing()
    s.stop(); p.stop()


def test_retained_messages():
    t = f"ft/retain/{uid()}"
    p = Client(); p.connect()
    p.pub(t, "v1", retain=True)
    p.pub(t, "v2", retain=True)
    s = Client(); s.connect(); s.sub(t)
    m = s.expect(t, "v2")
    assert m.retain
    p.pub(t, b"", retain=True)  # clear
    s.expect(t, b"")
    s2 = Client(); s2.connect(); s2.sub(t)
    s2.nothing()
    for c in (p, s, s2):
        c.stop()


def test_last_will_on_network_failure_only():
    w = Client(); w.connect(); w.sub("ft/will/#")
    dev = Client(will=(f"ft/will/a", "offline", 1, False)); dev.connect()
    dev.stop(graceful=False)
    w.expect("ft/will/a", "offline", timeout=5)
    dev2 = Client(will=(f"ft/will/b", "offline", 1, False)); dev2.connect()
    dev2.stop(graceful=True)
    w.nothing(1.0)
    w.stop()


def test_persistent_session_queues_qos1():
    cid = uid("persist")
    a = Client(client_id=cid, clean=False); a.connect(); a.sub("ft/queue/#", 1); a.stop()
    p = Client(); p.connect()
    for i in range(5):
        p.pub(f"ft/queue/{i}", str(i), qos=1)
    p.pub("ft/queue/q0", "lost", qos=0)
    p.stop()
    b = Client(client_id=cid, clean=False)
    _, session_present = b.connect()
    assert session_present
    for i in range(5):
        b.expect(f"ft/queue/{i}", str(i))
    b.nothing()
    b.stop()
    # clean up the session
    Client(client_id=cid, clean=True).connect()


def test_authentication_failures():
    bad = Client(password="wrong-password")
    rc, _ = bad.connect(expect_ok=False)
    assert rc.is_failure and rc.value in (4, 134), rc  # 4 = bad user name or password
    bad.c.loop_stop()
    anon = Client(user=None)
    rc, _ = anon.connect(expect_ok=False)
    assert rc.is_failure and rc.value in (5, 135), rc  # 5 = not authorized
    anon.c.loop_stop()


def test_device_acl():
    mon = Client(); mon.connect(); mon.sub("sensors/acltest/#", 0); mon.sub("ft/#", 0)
    dev = Client(user=DEV_USER, password=DEV_PW); dev.connect()
    rcs = dev.sub("ft/#", 0)
    assert rcs[0].is_failure, "device must not subscribe outside its ACL"
    dev.pub("sensors/acltest/temperature", "20")
    mon.expect("sensors/acltest/temperature", "20")
    dev.pub("ft/forbidden", "hack")
    mon.nothing(0.7)
    dev.stop(); mon.stop()


def test_mqtt5_rejected_with_protocol_version_error():
    c = Client(protocol=mqtt.MQTTv5)
    rc, _ = c.connect(expect_ok=False)
    assert rc.is_failure
    c.c.loop_stop()


def test_garbage_is_disconnected():
    with socket.create_connection((HOST, PORT), timeout=5) as s:
        s.sendall(b"\x00\x01\x02\x03 not mqtt at all")
        s.settimeout(5)
        assert s.recv(10) == b""  # closed by the broker


def test_keepalive_enforced():
    with socket.create_connection((HOST, PORT), timeout=10) as s:
        cid = b"ka-raw"
        user, pw = b"admin", ADMIN_PW.encode()
        vh = b"\x00\x04MQTT\x04" + bytes([0x02 | 0x80 | 0x40]) + struct.pack(">H", 1)
        payload = struct.pack(">H", len(cid)) + cid + struct.pack(">H", len(user)) + user + struct.pack(">H", len(pw)) + pw
        body = vh + payload
        s.sendall(bytes([0x10, len(body)]) + body)
        assert s.recv(4) == b"\x20\x02\x00\x00"
        t0 = time.time()
        s.settimeout(5)
        assert s.recv(10) == b""
        elapsed = time.time() - t0
        assert 1.2 < elapsed < 2.6, elapsed  # 1.5 x keep alive


def test_sys_topics():
    s = Client(); s.connect(); s.sub("$SYS/broker/version", 0)
    m = s.messages.get(timeout=15)
    assert b"mqttmon" in m.payload
    s.stop()


def test_many_connections():
    clients = []
    try:
        for i in range(200):
            c = mqtt.Client(mqtt.CallbackAPIVersion.VERSION2, client_id=f"many-{i}")
            c.username_pw_set("admin", ADMIN_PW)
            c.connect(HOST, PORT, keepalive=60)
            c.loop_start()
            clients.append(c)
        time.sleep(1.5)
        st = admin_session().get(f"{HTTP}/api/stats").json()["broker"]
        assert st["clients_connected"] >= 200
    finally:
        for c in clients:
            c.disconnect()
            c.loop_stop()


# ---------------------------------------------------------------- HTTP API


def admin_session() -> requests.Session:
    s = requests.Session()
    r = s.post(f"{HTTP}/api/auth/login", json={"username": "admin", "password": ADMIN_PW}, headers=CSRF)
    assert r.status_code == 200, r.text
    return s


def test_api_requires_auth_and_csrf():
    assert requests.get(f"{HTTP}/api/stats").status_code == 401
    r = requests.post(f"{HTTP}/api/auth/login", json={"username": "admin", "password": ADMIN_PW})
    assert r.status_code == 403  # no CSRF header
    r = requests.post(f"{HTTP}/api/auth/login", json={"username": DEV_USER, "password": DEV_PW}, headers=CSRF)
    assert r.status_code == 403  # devices cannot use the panel
    r = requests.get(f"{HTTP}/healthz")
    assert r.status_code == 200 and r.json()["status"] == "ok"
    h = requests.get(f"{HTTP}/").headers
    assert "default-src 'self'" in h["Content-Security-Policy"]
    assert h["X-Frame-Options"] == "DENY"


def test_history_and_topics_api():
    s = admin_session()
    topic = f"ft/history/{uid()}"
    p = Client(); p.connect()
    for v in (10, 20, 30, 40):
        p.pub(topic, json.dumps({"value": v, "unit": "°C"}))
    p.stop()
    time.sleep(1.0)  # storage writer flushes every 250 ms
    now = int(time.time() * 1000)
    h = s.get(f"{HTTP}/api/history", params={"topic": topic, "from": now - 60000, "to": now + 1000, "points": 1}).json()
    assert len(h["points"]) == 1
    pt = h["points"][0]
    assert pt["count"] == 4 and pt["min"] == 10 and pt["max"] == 40 and pt["avg"] == 25
    msgs = s.get(f"{HTTP}/api/messages", params={"topic": topic, "limit": 2}).json()
    assert [m["value"] for m in msgs] == [40, 30]
    tops = {t["topic"]: t for t in s.get(f"{HTTP}/api/topics").json()}
    assert tops[topic]["count"] == 4 and tops[topic]["unit"] == "°C" and tops[topic]["last_value"] == 40


def test_api_publish_and_clients():
    s = admin_session()
    sub = Client(); sub.connect(); sub.sub("ft/api/#")
    r = s.post(f"{HTTP}/api/publish", json={"topic": "ft/api/cmd", "payload": "on", "qos": 1, "retain": False}, headers=CSRF)
    assert r.status_code == 200, r.text
    sub.expect("ft/api/cmd", "on")
    clients = s.get(f"{HTTP}/api/clients").json()
    me = [c for c in clients if c["client_id"] == sub.c._client_id.decode()]
    assert me and me[0]["connected"] and me[0]["subscriptions"][0]["filter"] == "ft/api/#"
    r = s.delete(f"{HTTP}/api/clients/{me[0]['client_id']}", headers=CSRF)
    assert r.status_code == 200
    assert sub.disconnected.get(timeout=5) is not None
    sub.c.loop_stop()


def test_user_management_disconnects_changed_user():
    s = admin_session()
    name = uid("dev")
    r = s.put(f"{HTTP}/api/users/{name}", json={"password": "first-password", "role": "device", "acl": [{"pattern": "ft/%u/#", "access": "readwrite"}]}, headers=CSRF)
    assert r.status_code == 200, r.text
    c = Client(user=name, password="first-password"); c.connect()
    rcs = c.sub(f"ft/{name}/x", 0)
    assert not rcs[0].is_failure
    r = s.put(f"{HTTP}/api/users/{name}", json={"password": "second-password", "role": "device", "acl": []}, headers=CSRF)
    assert r.json()["disconnected"] == 1
    assert c.disconnected.get(timeout=5) is not None
    c.c.loop_stop()
    old = Client(user=name, password="first-password")
    rc, _ = old.connect(expect_ok=False)
    assert rc.is_failure
    old.c.loop_stop()
    assert s.delete(f"{HTTP}/api/users/{name}", headers=CSRF).status_code == 200


def test_websocket_live_feed():
    s = admin_session()
    cookie = "; ".join(f"{k}={v}" for k, v in s.cookies.items())
    ws_url = HTTP.replace("http", "ws", 1) + "/api/ws"
    # Cross-origin WebSocket must be refused.
    with pytest.raises(Exception):
        websocket.create_connection(ws_url, header=[f"Cookie: {cookie}"], origin="http://evil.example", timeout=5)
    ws = websocket.create_connection(ws_url, header=[f"Cookie: {cookie}"], origin=HTTP, timeout=5)
    hello = json.loads(ws.recv())
    assert hello["type"] == "stats" and "broker" in hello["data"]
    p = Client(); p.connect()
    topic = f"ft/live/{uid()}"
    deadline = time.time() + 6
    found = None
    while time.time() < deadline and not found:
        p.pub(topic, "42", qos=0)
        try:
            msg = json.loads(ws.recv())
        except Exception:
            continue
        if msg["type"] == "messages":
            found = next((m for m in msg["data"] if m["topic"] == topic), None)
    ws.close(); p.stop()
    assert found and found["value"] == 42
