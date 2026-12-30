"""Isolated Windows acceptance for the dev sidecar. Requires Go, Node, Python 3.10+,
psutil, requests and websocket-client. Examples from the code directory:

    python scripts/acceptance/runtime-stress.py --cycles 100
    python scripts/acceptance/runtime-stress.py --seconds 86400
    python scripts/acceptance/runtime-stress.py --seconds 240 --busy

Never accepts an external URL, project or existing database. Results go under
outputs/acceptance. Use a separate machine for comparable timing measurements.
"""

import argparse
from collections import Counter
from contextlib import closing
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import socket
import sqlite3
import statistics
import subprocess
import tempfile
import time

import psutil
import requests
import websocket


CODE = Path(__file__).resolve().parents[2]
HOST = "127.0.0.1"
PROJECTS = 100
NODE_SCRIPT = r"""
const fs = require('node:fs')
let count = 0
const server = require('node:http').createServer((req, res) => {
  res.writeHead(200, { 'Content-Type': 'text/html' })
  res.end('<html>fixture-' + process.pid + '</html>')
})
server.listen(PORT, '127.0.0.1', () => {
  fs.appendFileSync(__dirname + '/ready', process.pid + '\n')
  const timer = setInterval(() => {
    console.log('tick ' + (++count))
    if (fs.existsSync(__dirname + '/freeze')) {
      clearInterval(timer)
      fs.writeFileSync(__dirname + '/total.tmp', String(count))
      fs.renameSync(__dirname + '/total.tmp', __dirname + '/total')
    }
  }, TICK_MS)
})
process.on('SIGINT', () => server.close(() => process.exit(0)))
"""


def report(event, **fields):
    now = datetime.now(timezone.utc).isoformat(timespec="seconds")
    line = json.dumps(dict(clock=now, event=event, **fields))
    with (evidence / "history.jsonl").open("a", encoding="utf8") as log:
        print(line, file=log)
    print(line, flush=True)


def verify_owner():
    assert worker.poll() is None and process.is_running()
    assert process.ppid() == os.getpid() and Path(process.exe()) == exe
    assert any(
        c.status == psutil.CONN_LISTEN and c.laddr == (HOST, port)
        for c in process.net_connections(kind="tcp")
    )


def request(path, body=None, method=None):
    if body is not None or method:
        verify_owner()
    response = client.request(
        method or ("GET" if body is None else "POST"),
        base + path,
        json=body,
        timeout=45,
        allow_redirects=False,
    )
    if not 200 <= response.status_code < 300:
        raise RuntimeError(path, response.status_code, response.text[:250])
    return response.json() if response.content else None


def create_project(index):
    folder = root / f"fixture-{index:03d}"
    folder.mkdir()
    for _ in range(100):
        with socket.socket() as sock:
            sock.bind((HOST, 0))
            number = sock.getsockname()[1]
        if number not in reserved:
            reserved.add(number)
            break
    else:
        raise RuntimeError("Could not choose a unique test port")
    url = f"http://{HOST}:{number}/"
    script = folder / "start.cmd"
    script.write_text(
        f'@echo off\nrem rundock:ready {url}\nrem rundock:open {url}\nnode "%~dp0main.cjs"\n',
        encoding="ascii",
    )
    interval = 25 if args.busy and index <= 2 else 6500
    fixture = NODE_SCRIPT.replace("PORT", str(number)).replace("TICK_MS", str(interval))
    (folder / "main.cjs").write_text(fixture, encoding="ascii")
    candidate = request("/import", {"scriptPath": str(script)})
    assert not candidate.get("needsConfirm") and Path(candidate["cwd"]) == folder
    fields = (
        "entryScript",
        "cmd",
        "cwd",
        "env",
        "adapterType",
        "args",
        "portHints",
        "scriptHash",
        "name",
    )
    item = request("/apps", {k: candidate[k] for k in fields})
    return item["id"], number, url, folder / "ready"


def sample_lists(count):
    rows = request("/apps")
    assert len(rows) == count and all(a["status"] == "stopped" for a in rows)
    times = []
    for _ in range(101):
        start = time.monotonic()
        result = request("/apps")
        times.append((time.monotonic() - start) * 1000)
        assert result == rows
    report(
        "list",
        projects=count,
        median_ms=statistics.median(times),
        p95_ms=sorted(times)[95],
        max_ms=max(times),
    )


def wait_for(path, status):
    deadline = time.monotonic() + 35
    while time.monotonic() < deadline:
        view = request(path)
        if view["status"] == status and (status != "running" or view["lastUrl"]):
            return view
        time.sleep(0.1)
    raise TimeoutError(path, status, view["status"])


def launch(fixture, action="start"):
    aid, number, url, markers = fixture
    path = "/apps/" + aid
    previous = markers.read_text() if markers.exists() else ""
    request(path + "/" + action, {})
    view = wait_for(path, "running")
    assert view["runId"] and [s["port"] for s in view["services"]] == [number]
    listeners = {
        c.pid
        for c in psutil.net_connections(kind="tcp")
        if c.status == psutil.CONN_LISTEN and c.laddr == (HOST, number)
    }
    assert len(listeners) == 1
    pid = listeners.pop()
    parent = psutil.Process(view["pid"])
    child = psutil.Process(pid)
    assert child in parent.children(recursive=True)
    used.add(number)
    assert markers.read_text() == previous + f"{pid}\n"
    assert client.get(url, timeout=4, allow_redirects=False).text == f"<html>fixture-{pid}</html>"
    return view["runId"], parent, child


def cycle(fixtures, count):
    runs = set()
    times = {"start": [], "restart": [], "stop": []}
    for n in range(count):
        fixture = fixtures[n % len(fixtures)]
        path = "/apps/" + fixture[0]
        previous = None
        for op in ("start", "restart"):
            started = time.monotonic()
            result = launch(fixture, op)
            times[op].append(time.monotonic() - started)
            if previous is not None:
                assert not any(p.is_running() for p in previous[1:])
            assert result[0] not in runs
            runs.add(result[0])
            previous = result
        started = time.monotonic()
        request(path + "/stop", {})
        view = wait_for(path, "stopped")
        times["stop"].append(time.monotonic() - started)
        assert not any(p.is_running() for p in result[1:])
        assert not any(view.get(k) for k in ("runId", "services", "pid", "lastUrl"))
        assert_released(fixture[1])
        if (n + 1) % 10 == 0 or n + 1 == count:
            report(
                "cycles",
                completed=n + 1,
                instances=len(runs),
                median_seconds={key: statistics.median(samples) for key, samples in times.items()},
            )


def assert_released(number):
    with socket.socket() as sock:
        sock.settimeout(1)
        assert sock.connect_ex((HOST, number)) != 0, number


def watch(query):
    ws = websocket.create_connection(
        f"ws://{HOST}:{port}/ws?{query}",
        timeout=6,
        http_no_proxy=[HOST],
        suppress_origin=True,
    )
    assert json.loads(ws.recv())["type"] == "hello"
    return ws


def tick(row):
    text = row["text"].strip()
    if row["stream"] == "stdout" and text.startswith("tick "):
        return int(text[5:])
    return None


def read_ticks(ws, aid, run_id, duration, last):
    end = time.monotonic() + duration
    while time.monotonic() < end:
        ws.settimeout(max(0.01, min(18, end - time.monotonic())))
        try:
            msg = json.loads(ws.recv())
        except websocket.WebSocketTimeoutException:
            continue
        assert msg["type"] == "app:log" and msg["appId"] == aid and msg["runId"] == run_id
        index = tick(msg["log"])
        if index:
            assert last == 0 or index == last + 1, (last, index)
            last = index
    return last


def read_logs(aid, run_id):
    # The first page contains the newest rows. Walk backwards so that a
    # continuing writer cannot make the end of the scan move indefinitely.
    before = 0
    count = 0
    newest = 0
    while True:
        page = request(f"/apps/{aid}/logs?limit=500&before={before}")
        assert page["runId"] == run_id
        for row in reversed(page["logs"]):
            assert not before or row["id"] < before
            before = row["id"]
            index = tick(row)
            if index:
                if count == 0:
                    newest = index
                assert index == newest - count, (index, newest, count)
                count += 1
        if len(page["logs"]) < 500:
            assert count == newest, (count, newest)
            return count


def soak(fixtures, seconds):
    active = {}
    for fixture in fixtures:
        aid, number, url, _ = fixture
        active[aid] = (number, url, *launch(fixture))
    key = fixtures[0][0]
    rid = active[key][2]
    start = time.monotonic()
    last = 0
    sample_every = 0.25 if args.busy else 60
    with closing(watch("logs=" + key)) as ws:
        while True:
            verify_owner()
            with closing(watch("scope=dashboard")):
                pass
            before = time.monotonic()
            rows = request("/apps")
            latency = 1000 * (time.monotonic() - before)
            running = {a["id"]: a for a in rows if a["status"] != "stopped"}
            assert len(rows) == PROJECTS and running.keys() == active.keys(), Counter(
                a["status"] for a in rows
            )
            for aid, (number, url, run_id, parent, child) in active.items():
                app = running[aid]
                assert (
                    app["runId"] == run_id and app["status"] == "running" and app["pid"] == parent.pid
                )
                assert parent.is_running() and child.is_running()
                assert [s["port"] for s in app["services"]] == [number]
                assert (
                    client.get(url, timeout=4, allow_redirects=False).text
                    == f"<html>fixture-{child.pid}</html>"
                )
            database = (data / "launcher.db").as_uri() + "?mode=ro"
            with closing(sqlite3.connect(database, uri=True)) as db:
                hot = db.execute("SELECT COUNT(*) FROM logs WHERE app_run_id=?", (rid,)).fetchone()[0]
                pages = db.execute(
                    "SELECT COUNT(*) FROM log_archive WHERE app_run_id=?", (rid,)
                ).fetchone()[0]
            cpu = process.cpu_times()
            mem = process.memory_info()
            elapsed = time.monotonic() - start
            report(
                "sample",
                elapsed_s=elapsed,
                list_ms=latency,
                handles=process.num_handles(),
                threads=process.num_threads(),
                private_bytes=mem.private,
                rss=mem.rss,
                cpu_s=cpu.user + cpu.system,
                hot=hot,
                archive_blocks=pages,
                last_ws_tick=last,
                db_bytes=sum(p.stat().st_size for p in data.glob("launcher.db*")),
            )
            if elapsed >= seconds:
                break
            last = read_ticks(ws, key, rid, min(sample_every, seconds - elapsed), last)

        # Freeze both sources while still subscribed. The DB can legitimately
        # advance while the client reads its last page, especially in busy mode.
        folders = {aid: marker.parent for aid, _, _, marker in fixtures}
        for folder in folders.values():
            (folder / "freeze").touch()
        totals = {}
        deadline = time.monotonic() + 20
        while time.monotonic() < deadline:
            last = read_ticks(ws, key, rid, 0.2, last)
            for aid, folder in folders.items():
                total = folder / "total"
                if aid not in totals and total.exists():
                    totals[aid] = int(total.read_text(encoding="ascii"))
            if len(totals) == len(active) and last == totals[key]:
                break
        else:
            raise AssertionError(("numbered log stream did not drain", last, totals))
        report("cutoff", ws_final=last, emitted=totals)

    for aid, (number, _, run_id, parent, child) in active.items():
        path = "/apps/" + aid
        request(path + "/stop", {})
        wait_for(path, "stopped")
        assert not parent.is_running() and not child.is_running()
        assert_released(number)
        count = read_logs(aid, run_id)
        assert count == totals[aid] and count > 0, (aid, count, totals)
        report("checked", ticks=count, run_id=run_id)


def execute():
    ready = data / "sidecar.port"
    for _ in range(200):
        if ready.exists() and ready.stat().st_size:
            break
        if worker.poll() is not None:
            raise RuntimeError("Development worker exited. See backend.log")
        time.sleep(0.1)
    global port, base
    port = int(ready.read_text())
    base = f"http://{HOST}:{port}/api"
    verify_owner()
    assert request("/health")["version"] == "dev" and not request("/apps")
    request("/settings", {"grace_period_seconds": "1"}, "PATCH")
    fixtures = []
    for count in (18, 36, PROJECTS):
        fixtures.extend(create_project(i + 1) for i in range(len(fixtures), count))
        time.sleep(3)
        sample_lists(count)
    if args.cycles:
        cycle(fixtures[5:20], args.cycles)
    if args.seconds:
        soak(fixtures[:2], args.seconds)


def shutdown():
    try:
        if worker.poll() is None and port:
            verify_owner()
            assert all(Path(a["entryScript"]).is_relative_to(root) for a in request("/apps"))
            request("/desktop/shutdown", {})
            worker.wait(timeout=25)
    finally:
        if worker.poll() is None:
            worker.terminate()
            worker.wait(timeout=10)
    assert worker.returncode == 0, worker.returncode
    if port:
        assert_released(port)
    for number in used:
        assert_released(number)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cycles", type=int, default=0)
    parser.add_argument("--seconds", type=int, default=0)
    parser.add_argument("--busy", action="store_true", help="emit numbered logs every 25 ms during a soak")
    args = parser.parse_args()
    if args.busy and not args.seconds:
        parser.error("--busy requires --seconds")
    if not __debug__ or os.name != "nt":
        parser.error("Use Windows with Python assertions enabled")
    if args.cycles < 0 or args.seconds < 0 or 0 < args.seconds < 15:
        parser.error("Use nonnegative cycles and at least 15 seconds for a soak")
    out = CODE / "outputs/acceptance"
    out.mkdir(exist_ok=True, parents=True)
    evidence = Path(tempfile.mkdtemp(prefix="runtime-", dir=out))
    print("Report:", evidence, flush=True)
    reserved = set()
    used = set()
    port = None
    with tempfile.TemporaryDirectory(prefix="rundock-check-") as tmp, requests.Session() as client:
        client.trust_env = False
        root = Path(tmp).resolve()
        data = root / "data"
        data.mkdir()
        exe = root / "sidecar-dev.exe"
        subprocess.run(
            ["go", "build", "-o", str(exe), "./cmd/launcher-sidecar"],
            cwd=CODE / "sidecar",
            check=True,
            creationflags=subprocess.CREATE_NO_WINDOW,
        )
        env = dict(
            os.environ,
            APPDATA=tmp,
            LOCALAPPDATA=tmp,
            LAUNCHER_DATA_DIR=str(data),
            LAUNCHER_DEV="1",
            LAUNCHER_PORT="0",
            NO_PROXY=HOST,
        )
        env.pop("LAUNCHER_SUPERVISOR_PID", None)
        with (evidence / "backend.log").open("wb") as log:
            worker = subprocess.Popen(
                [str(exe)],
                cwd=root,
                env=env,
                stdin=subprocess.DEVNULL,
                stdout=log,
                stderr=subprocess.STDOUT,
                creationflags=subprocess.CREATE_NO_WINDOW,
            )
            process = psutil.Process(worker.pid)
            try:
                execute()
            finally:
                shutdown()
        report("passed", cycles=args.cycles, seconds=args.seconds)
