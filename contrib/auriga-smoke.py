#!/usr/bin/env python3
"""Exercise an installed Auriga binary and remove the smoke fixtures on exit."""

import argparse
import contextlib
import csv
import fcntl
import functools
import gzip
import hashlib
import http.server
import json
import os
import re
import shutil
import signal
import socket
import stat
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request
from pathlib import Path

sys.dont_write_bytecode = True
try:
    import yaml
except ImportError:
    sys.exit("auriga-smoke: install PyYAML for Python 3 (for example, python3-pyyaml on Fedora)")


HOME = Path.home()
CONFIG = HOME / ".config/auriga/config.yaml"
UNIT_DIR = HOME / ".config/systemd/user"
QWEN = "qwen3.8-27b-dflash2-q4"
VLLM = "gemma4-26b-ciru-vllm"
STRATA = "edge0-120b-strata"
ANSI = re.compile(r"\x1b\[[0-?]*[ -/]*[@-~]")


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def stop_child(child, grace=15):
    if child.poll() is None:
        child.terminate()
        try:
            child.wait(timeout=grace)
        except subprocess.TimeoutExpired:
            child.kill()
            child.wait()


@contextlib.contextmanager
def serve_fixture(payload):
    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

        def log_message(self, *_):
            pass

    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield f"http://127.0.0.1:{server.server_port}"
        finally:
            server.shutdown()
            thread.join()


class Smoke:
    def __init__(self, binary, evidence):
        self.binary = str(binary)
        self.dir = evidence
        self.results = []
        self.settings = yaml.safe_load(CONFIG.read_text())
        settings = self.settings.get("llama_server", {})
        self.port = settings.get("slot_1_port", 8090)
        self.other_port = settings.get("slot_2_port", 8091)
        self.unit = f"auriga-llama-server-{self.port}.service"
        self.other = f"auriga-llama-server-{self.other_port}.service"
        self.strata = f"auriga-strata-{self.port}.service"
        self.config = self.dir / "smoke.yaml"
        self.suites = self.dir / "suites"
        self.runs = self.dir / "runs"
        self.backup = self.dir / "backup"
        self.tmp = self.dir / "tmp"
        self.tmp.mkdir()
        self.env = dict(os.environ, TMPDIR=str(self.tmp))

    def run(self, label, command, *, env=None, timeout=60, expected_error=None):
        path = self.dir / f"{label}.log"
        with (
            path.open("w") as log,
            subprocess.Popen(command, stdout=log, stderr=subprocess.STDOUT, env=env or self.env) as child,
        ):
            try:
                status = child.wait(timeout)
            except (KeyboardInterrupt, subprocess.TimeoutExpired):
                # The CLI may itself be rolling back a slot mutation.
                stop_child(child, grace=330)
                raise
        text = ANSI.sub("", path.read_text(errors="replace"))
        if expected_error is None:
            failure = re.search(r"(?m)^(?:panic|Error):\s*(.+)", text)
            detail = f": {failure[1]}" if failure else ""
            require(status == 0, f"{label} exited {status}{detail}")
        else:
            require(status != 0 and re.search(expected_error, text), f"{label} did not return the expected rejection")
        return text

    def cli(self, label, *args, config=None, **options):
        command = [self.binary]
        if config is not None:
            command.extend(("--config", str(config)))
        return self.run(label, [*command, *map(str, args)], **options)

    def case(self, label, action):
        try:
            action()
        except (RuntimeError, ValueError, KeyError, TypeError, OSError, subprocess.SubprocessError, yaml.YAMLError) as error:
            self.record(label, "FAIL", str(error))
            return False
        self.record(label, "PASS")
        return True

    def record(self, label, status, detail=""):
        print(f"{status:4} {label}" + (f": {detail}" if detail else ""), flush=True)
        self.results.append(status)

    def write_yaml(self, path, value):
        path.write_text(yaml.safe_dump(value))

    def add_suite(self, name, count):
        path = self.suites / name
        path.mkdir(parents=True)
        self.write_yaml(path / "suite.yaml", {
            "name": name, "format": "gsm8k", "language": "text", "problems": "problems.jsonl",
        })
        problems = [
            {"task_id": f"addition-{i:02}", "prompt": f"What is {i} + 25? End with #### followed by the number.",
             "test": f"#### {i + 25}"}
            for i in range(17, 17 + count)
        ]
        (path / "problems.jsonl").write_text("".join(json.dumps(problem) + "\n" for problem in problems))
        return path / "problems.jsonl"

    def prepare(self):
        self.backup.mkdir()
        shutil.copy2(CONFIG, self.backup / CONFIG.name)
        for unit in (self.unit, self.other, self.strata):
            if (UNIT_DIR / unit).exists():
                shutil.copy2(UNIT_DIR / unit, self.backup / unit)
        config = yaml.safe_load(CONFIG.read_text())
        config.setdefault("benchmark", {}).update(max_tokens=1024, suites_dir=str(self.suites), results_dir=str(self.runs))
        self.write_yaml(self.config, config)
        self.add_suite("smoke", 1)
        self.initial_pids = {unit: self.pid(unit) for unit in (self.unit, self.other, self.strata)}

    @staticmethod
    def systemctl(*args, check=True):
        return subprocess.run(
            ["systemctl", "--user", *args], text=True, capture_output=True, check=check, timeout=45,
        ).stdout.strip()

    def pid(self, unit):
        return self.systemctl("show", unit, "--property=MainPID", "--value", check=False)

    @staticmethod
    def healthy(port):
        with contextlib.suppress(OSError), urllib.request.urlopen(
            f"http://127.0.0.1:{port}/health", timeout=3
        ) as response:
            return response.status == 200
        return False

    def status(self, label, profile, backend, management="systemd"):
        output = self.cli(label, "ps", config=self.config)
        rows = [line.split() for line in output.splitlines()]
        require(any(row[:2] == [profile, "1"] and row[3:5] == [str(self.port), backend]
                    and row[6:8] == ["healthy", management] for row in rows if len(row) >= 8),
                f"{label}: expected healthy {profile} on slot 1 ({backend}, {management})")
        require("draft:" not in output, "ps printed a drafter filename")
        return output

    def unchanged(self, *, all_pids=False):
        require(CONFIG.read_bytes() == (self.backup / CONFIG.name).read_bytes(), "live YAML changed")
        for unit in ((self.unit, self.other, self.strata) if all_pids else (self.other,)):
            before, after = self.backup / unit, UNIT_DIR / unit
            require(before.exists() == after.exists() and
                    (not before.exists() or before.read_bytes() == after.read_bytes()), f"{unit} changed")
            require(self.pid(unit) == self.initial_pids[unit], f"{unit} PID changed")

    def identity(self, expected):
        version = self.cli("version", "version").strip()
        if expected:
            require(f"(commit: {expected})" in version, f"unexpected version: {version}")
        with open(self.binary, "rb") as binary:
            checksum = hashlib.file_digest(binary, "sha256").hexdigest()
        print(f"{version}; SHA256 {checksum}", flush=True)
        output = self.status("baseline-ps", QWEN, "llama-server")
        require(any(row[1:2] == ["2"] and row[3:4] == [str(self.other_port)] and row[6:8] == ["healthy", "systemd"]
                    for row in map(str.split, output.splitlines())), "slot 2 is not healthy and managed")
        profiles = self.cli("profiles", "profile", "list")
        require(any("PORT" in row.split() and "BIN" in row.split() for row in profiles.splitlines()),
                "profile list lacks PORT or BIN")
        rows = [re.split(r"\s{2,}", line.strip()) for line in profiles.splitlines()]
        for profile in (QWEN, VLLM, STRATA):
            row = next((row for row in rows if row[:1] == [profile]), [])
            require(len(row) >= 9 and row[-1] != "-", f"profile list did not show a binary for {profile}")
            default_port = self.other_port if row[2] == "moe" else self.port
            expected_port = self.settings["profiles"][profile].get("port", default_port)
            require(row[3] == str(expected_port), f"profile list did not show the configured port for {profile}")
        self.cli("show-config", "show", "config")

    def catalogs(self):
        for backend in ("all", "ollama", "llama-server"):
            output = self.cli(f"models-{backend}", "model", "list", "--backend", backend)
            require("Cannot reach" not in output and "Cannot read" not in output, f"{backend} catalog unavailable")
        self.cli("suites", "benchmark", "suites")
        self.cli("validate-profiles", "profile", "validate")

    def previews(self):
        self.cli("preview-prune", "profile", "prune", "--dry-run")
        self.cli("preview-switch", "--dry-run", "--yes", "profile", "switch", VLLM, "--slot", 1, "--persistent",
                 "--ctx-size", 8192, config=self.config)
        self.unchanged(all_pids=True)

    def refusals(self):
        self.cli("wrong-port", "--yes", "profile", "switch", STRATA, "--slot", 2, "--persistent",
                 config=self.config, expected_error="pinned.*incompatible")
        for label, args in (
            ("inactive-stop", ("profile", "stop", VLLM)),
            ("inactive-bench", ("benchmark", "run", "--profile", VLLM, "--suite", "smoke")),
        ):
            self.cli(label, "--yes", *args, config=self.config, expected_error="no identified inference instance")
        require(not self.runs.exists(), "inactive benchmark published results")
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            listener.listen()
            config = yaml.safe_load(self.config.read_text())
            config["llama_server"]["slot_1_port"] = listener.getsockname()[1]
            fixture = self.dir / "unmanaged.yaml"
            self.write_yaml(fixture, config)
            self.cli("force-unmanaged", "--yes", "profile", "switch", VLLM, "--slot", 1, "--force",
                     config=fixture, expected_error="port .* is not available")
            with socket.create_connection(listener.getsockname(), timeout=2):
                pass
        self.unchanged(all_pids=True)

    def assets(self):
        weights = self.dir / "fixture-gguf"
        projectors = self.dir / "fixture-mmproj"
        weights.mkdir()
        projectors.mkdir()
        model = weights / "fixture.gguf"
        model.write_bytes(b"fixture")
        config = self.dir / "assets.yaml"
        initial = {"llama_server": {"gguf_dir": str(weights), "mmproj_dir": str(projectors)},
                   "profiles": {"fixture": {"model": model.name}}, "metadata": {"keep": "value"}}
        config.write_text("# Smoke fixture comment\n" + yaml.safe_dump(initial))
        config.chmod(0o600)
        self.cli("create-profile", "-y", "profile", "create", "preview", "--repo", "fixture/model",
                 "--model", "preview.gguf", "--type", "moe", "--port", 18290, config=config)
        profile = yaml.safe_load(config.read_text())["profiles"]["preview"]
        require(profile["port"] == 18290 and profile["type"] == "moe", "profile overrides were not written")
        self.cli("delete-profile", "profile", "delete", "preview", config=config)
        require(yaml.safe_load(config.read_text()) == initial and config.read_text().startswith("# Smoke fixture comment")
                and config.stat().st_mode & 0o777 == 0o600, "create/delete changed unrelated configuration")
        for name, args in (
            ("sync", ("profile", "sync", "--name", "fixture")),
            ("ensure", ("model", "ensure", "--profile", "fixture")),
        ):
            require("All files present" in self.cli(name, *args, config=config), f"{name} did not find the fixture")
        for domain in ("profile", "model"):
            orphan = weights / "orphan.gguf"
            orphan.write_bytes(b"orphan")
            flags = ("--backend", "llama-server") if domain == "model" else ()
            output = self.cli(f"prune-{domain}", "--yes", domain, "prune", *flags, config=config)
            require(model.is_file() and not orphan.exists() and "Failed to delete" not in output,
                    f"{domain} prune did not remove only the orphan")

    def downloads(self):
        repo = "ggml-org/test-model-stories260K"
        filename = "stories260K-f32.gguf"
        copies = []
        for kind in ("setup", "sync"):
            root = self.dir / f"download-{kind}"
            root.mkdir()
            config = root / "config.yaml"
            data = {"llama_server": {"gguf_dir": str(root), "mmproj_dir": str(root)}, "profiles": {}}
            if kind == "sync":
                data["profiles"]["tiny"] = {"repo": repo, "model": filename}
            self.write_yaml(config, data)
            args = ("setup", "tiny", "--repo", repo) if kind == "setup" else ("sync", "--name", "tiny")
            self.cli(f"download-{kind}", "--yes", "profile", *args, config=config, timeout=180)
            copies.append((root / filename).read_bytes())
        require(copies[0] == copies[1] and copies[0].startswith(b"GGUF"), "setup/sync downloaded different GGUFs")
        root = self.dir / "download-preview"
        root.mkdir()
        config = root / "config.yaml"
        self.write_yaml(config, {"llama_server": {"gguf_dir": str(root)}, "profiles": {}})
        before = config.read_bytes()
        self.cli("setup-dry-run", "--dry-run", "--yes", "profile", "setup", "tiny", "--repo", repo, config=config)
        require(config.read_bytes() == before and list(root.iterdir()) == [config], "setup dry run wrote files")

    def utilities(self):
        self.cli("help", "help", "benchmark", "run")
        for shell in ("bash", "fish", "powershell", "zsh"):
            default = self.cli(f"completion-{shell}", "completion", shell)
            minimal = self.cli(f"completion-{shell}-minimal", "completion", shell, "--no-descriptions")
            require(default and minimal and default != minimal, f"{shell} completion flag had no effect")
        fixture = (self.suites / "smoke/problems.jsonl").read_bytes()
        isolated = self.dir / "suite-home"
        isolated.mkdir()
        env = dict(self.env, HOME=str(isolated))
        with serve_fixture(gzip.compress(fixture)) as url:
            self.cli("download-suite", "--yes", "benchmark", "download", "smoke-download",
                     "--url", url, "--compressed", "--description", "Smoke fixture", "--format", "gsm8k",
                     "--language", "text", "--runner", "fixture", env=env)
        suite = isolated / ".config/auriga/suites/smoke-download"
        manifest = yaml.safe_load((suite / "suite.yaml").read_text())
        require((suite / "problems.jsonl").read_bytes() == fixture and
                [manifest[k] for k in ("description", "format", "language", "runner")]
                == ["Smoke fixture", "gsm8k", "text", "fixture"], "downloaded suite or manifest differs")
        template = self.cli("sweep-init", "sweep", "init", QWEN)
        require(yaml.safe_load(template)["profile"] == QWEN, "sweep template points at the wrong profile")

    def watch(self):
        path = self.dir / "watch.log"
        with (
            path.open("w") as log,
            subprocess.Popen([self.binary, "ps", "--watch", "1"], stdout=log, stderr=subprocess.STDOUT,
                             env=self.env) as child,
        ):
            try:
                deadline = time.monotonic() + 40
                while time.monotonic() < deadline and child.poll() is None:
                    if path.read_text().count("Refreshing every 1s") >= 2:
                        child.send_signal(signal.SIGINT)
                        require(child.wait(timeout=15) == 0, "ps --watch did not stop cleanly")
                        return
                    time.sleep(0.2)
                raise RuntimeError("ps --watch did not refresh twice")
            finally:
                stop_child(child)

    def ollama(self):
        executable = shutil.which("ollama")
        require(executable, "ollama is not on PATH")
        model = self.dir / "download-sync/stories260K-f32.gguf"
        require(model.is_file(), "tiny GGUF was not downloaded")
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
        url = f"http://127.0.0.1:{port}"
        models = self.dir / "ollama-models"
        models.mkdir()
        home = self.dir / "ollama-home"
        home.mkdir()
        env = dict(self.env, HOME=str(home), OLLAMA_HOST=url)
        env.pop("OLLAMA_MODELS", None)
        names = {"smoke-gguf:latest", "smoke-modelfile:latest"}
        config = self.dir / "ollama.yaml"
        self.write_yaml(config, {"ollama": {"host": url, "models": sorted(names)}})

        def tags():
            with urllib.request.urlopen(f"{url}/api/tags", timeout=3) as response:
                return {model["name"] for model in json.load(response)["models"]}

        with (
            (self.dir / "ollama-server.log").open("w") as log,
            subprocess.Popen([executable, "serve"], stdout=log, stderr=subprocess.STDOUT,
                             env=dict(env, OLLAMA_MODELS=str(models))) as server,
        ):
            try:
                deadline = time.monotonic() + 30
                while time.monotonic() < deadline and server.poll() is None:
                    try:
                        require(tags() == set(), "refusing to mutate a nonempty Ollama catalog")
                        break
                    except OSError:
                        time.sleep(0.2)
                else:
                    raise RuntimeError("isolated Ollama did not start")
                require(server.poll() is None, "isolated Ollama exited")
                self.cli("ollama-create-gguf", "-v", "model", "create", "--name", "smoke-gguf",
                         "--gguf", model, config=config, env=env)
                modelfile = self.dir / "Modelfile"
                modelfile.write_text("FROM smoke-gguf:latest\nPARAMETER temperature 0.1\n")
                self.cli("ollama-create-modelfile", "model", "create", "--name", "smoke-modelfile",
                         "--modelfile", modelfile, config=config, env=env)
                require(tags() == names, "Ollama catalog did not contain both imported fixtures")
                output = self.cli("ollama-ensure", "model", "ensure", "--backend", "ollama",
                                  config=config, env=env)
                require(output.count("Already available:") == len(names), "ensure did not find both models")
                self.cli("ollama-prune", "--yes", "model", "prune", "--backend", "ollama", config=config, env=env)
                require(tags() == set(), "prune did not remove the isolated Ollama models")
            finally:
                stop_child(server)

    def switch(self, profile, backend):
        self.cli(f"switch-{backend}", "--yes", "profile", "switch", profile, "--slot", 1, "--persistent",
                 "--ctx-size", 8192, config=self.config, timeout=240)
        self.status(f"ps-{backend}", profile, backend)
        self.unchanged()

    def measure(self, profile, backend):
        self.cli(f"bench-{backend}", "--yes", "benchmark", "run", "--profile", profile, "--suite", "smoke",
                 "--timeout", 120, config=self.config, timeout=240)
        summary = json.loads((self.runs / "latest/summary.json").read_text())
        require(len(summary) == 1 and summary[0]["success"] and summary[0]["backend"] == backend,
                f"expected one successful benchmark on {backend}")
        self.performance(profile, backend)

    def performance(self, profile, backend):
        config, flags, cache = self.config, (), None
        if backend == "llama-server":
            # Test subprocess invocation and cache without running a long perplexity computation.
            tool = self.dir / "llama-perplexity-fixture"
            tool.write_text("#!/bin/sh\nprintf 'Final estimate: PPL = 7.2500 +/- 0.1250\\n'\n")
            tool.chmod(0o700)
            dataset = self.dir / "perplexity.txt"
            dataset.write_text("Smoke fixture\n")
            cache = self.dir / "perplexity.json"
            settings = yaml.safe_load(config.read_text())
            settings["llama_server"]["perplexity"] = {"bin": str(tool), "dataset": str(dataset), "cache": str(cache)}
            config = self.dir / "perf.yaml"
            self.write_yaml(config, settings)
            flags = ("--ppl",)
        output = self.cli(f"perf-{backend}", "show", "perf", profile, *flags, config=config, timeout=240)
        if cache is not None:
            require("7.2500" in output and cache.is_file(),
                    "perplexity flag did not display and cache the fixture result")
        rows = [re.split(r"\s{2,}", line.strip()) for line in output.splitlines()]
        require(any(row[0] == profile and re.fullmatch(r"[1-9]\d*ms", row[6]) and
                    all(re.match(r"\d+\.\d+ (?:\(|tok/s)", value) for value in row[8:10])
                    for row in rows if len(row) >= 10),
                f"no measured performance row for {profile}")

    def readers(self):
        runs = sorted(path.name for path in self.runs.iterdir()
                      if not path.is_symlink() and (path / "summary.json").is_file())
        require(len(runs) >= 2, "fewer than two completed benchmark runs")
        output = self.cli("bench-list", "benchmark", "list", config=self.config)
        require(all(name in output for name in runs), "benchmark list omitted completed runs")
        latest = (self.runs / "latest").resolve().name
        output = self.cli("bench-show", "benchmark", "show", "latest", config=self.config)
        require(latest in output, "benchmark show returned the wrong run")
        output = self.cli("bench-compare", "benchmark", "compare", *runs[:2], config=self.config)
        require(all(name in output for name in runs[:2]), "benchmark comparison omitted a run")

    def rollback(self):
        fault = yaml.safe_load(self.config.read_text())
        fault["profiles"][VLLM]["bin"] = "/usr/bin/false"
        fault["llama_server"]["health_timeout"] = 3
        config = self.dir / "rollback.yaml"
        self.write_yaml(config, fault)
        self.cli("rollback", "--yes", "profile", "switch", VLLM, "--slot", 1, "--persistent",
                 "--ctx-size", 8192, config=config, timeout=240,
                 expected_error=f"replacement failed; restored {re.escape(QWEN)}")
        self.status("rollback-ps", QWEN, "llama-server")
        require(self.systemctl("is-enabled", self.unit) == "enabled", "rollback did not restore enablement")
        self.unchanged()

    def sweep(self, format):
        config = self.dir / "sweep.yaml"
        self.write_yaml(config, {"profile": QWEN, "slot": 1, "iterations": 1, "parameters": {"threads": ["16"]}})
        self.cli(f"sweep-validate-{format}", "sweep", "validate", "--config", config)
        report_dir = HOME / ".config/auriga/sweep-results"
        existed = report_dir.exists()
        previous = set(report_dir.iterdir()) if existed else set()
        label = f"sweep-{format}"
        local = self.dir / f"sweep-report.{format}"
        try:
            self.cli(label, "--yes", "sweep", "run", "--config", config, "--format", format, timeout=300)
        finally:
            log = self.dir / f"{label}.log"
            if log.exists():
                output = ANSI.sub("", log.read_text(errors="replace"))
                report = re.search(r"Report saved to (.+)", output)
                if report:
                    path = Path(report[1].strip())
                    require(path.parent == report_dir and path not in previous and not path.is_symlink() and
                            re.fullmatch(rf"{re.escape(QWEN)}-\d{{4}}-\d\d-\d\dT\d\d-\d\d-\d\d\.{format}", path.name),
                            "refusing to clean up an unrecognized or pre-existing sweep report")
                    try:
                        shutil.copy2(path, local)
                    finally:
                        path.unlink()
            if not existed and report_dir.is_dir() and not any(report_dir.iterdir()):
                report_dir.rmdir()
        require(local.is_file(), "sweep did not publish a report")
        if format == "json":
            result = json.loads(local.read_text())
            require(result["complete"] and len(result["results"]) == 1, "sweep did not finish one trial")
            row = result["results"][0]
            require(not row.get("error") and row["ttft_ms"] > 0 and row["no_think"]["median"] > 0,
                    "sweep report is missing successful measurements")
        else:
            with local.open() as stream:
                rows = list(csv.DictReader(stream))
            require(len(rows) == 1 and float(rows[0]["ttft_ms"]) > 0 and not rows[0].get("error"),
                    "CSV sweep lacks a successful measurement")
        self.status(f"sweep-ps-{format}", QWEN, "llama-server")
        self.unchanged()

    def interrupt(self):
        self.add_suite("smoke-interrupt", 12)

        def successes():
            saved = {}
            for path in self.runs.glob("smoke-interrupt-*/problems/*/metadata.json"):
                with contextlib.suppress(json.JSONDecodeError):
                    content = path.read_bytes()
                    if json.loads(content)["success"]:
                        saved[path] = hashlib.sha256(content).hexdigest()
            return saved

        def until(label, threshold, *extra):
            args = [self.binary, "--config", str(self.config), "--yes", "benchmark", "run", "--slot", "1",
                    "--suite", "smoke-interrupt", "--timeout", "45", "--temperature", "0", *extra]
            with (
                (self.dir / f"{label}.log").open("w") as log,
                subprocess.Popen(args, stdout=log, stderr=subprocess.STDOUT, env=self.env) as child,
            ):
                try:
                    deadline = time.monotonic() + 150
                    while time.monotonic() < deadline and child.poll() is None:
                        if len(successes()) >= threshold:
                            child.send_signal(signal.SIGINT)
                            require(child.wait(timeout=20) in (-signal.SIGINT, 1, 130),
                                    "benchmark did not report interruption")
                            return successes()
                        time.sleep(0.1)
                    raise RuntimeError(f"benchmark stopped before {threshold} persisted successes")
                finally:
                    stop_child(child)

        first = until("interrupt", 3)
        run = (self.runs / "latest").resolve()
        require(len(first) < 12 and all(path.parents[2] == run for path in first),
                "interrupted benchmark completed or latest points at a different run")
        had_summary = (run / "summary.json").is_file()
        second = until("resume", len(first) + 1, "--resume", run.name)
        require(all(second.get(path) == digest for path, digest in first.items()), "resume rewrote prior successes")
        require((self.dir / "resume.log").read_text().count("already passed") >= len(first),
                "resume did not mark completed problems as skipped")
        print(f"     {len(first)} successes before SIGINT; summary published: {had_summary}; "
              f"{len(second)} successes after resuming", flush=True)

    def retry_failed(self):
        problems = self.add_suite("smoke-retry", 1)
        original = problems.read_text()
        problem = json.loads(original)
        problem["test"] = "#### 424242"
        problems.write_text(json.dumps(problem) + "\n")
        args = ("--yes", "benchmark", "run", "--slot", 1, "--suite", "smoke-retry", "--temperature", 0,
                "--timeout", 90)
        self.cli("retry-initial", *args, config=self.config, timeout=150)
        run = (self.runs / "latest").resolve()
        summary = run / "summary.json"
        require(not json.loads(summary.read_text())[0]["success"], "fixture did not produce the expected failure")
        problems.write_text(original)
        output = self.cli("retry-default", *args, "--resume", run.name, config=self.config, timeout=150)
        require("already failed" in output, "resume did not skip the failed problem by default")
        self.cli("retry-failed", *args, "--resume", run.name, "--retry-failed", config=self.config, timeout=150)
        require(json.loads(summary.read_text())[0]["success"], "retry did not replace the original failure")

    def daemon(self):
        self.cli("named-stop", "--yes", "profile", "stop", QWEN, config=self.config)
        require(not self.healthy(self.port), "named stop left the endpoint healthy")
        self.cli("serve-daemon", "--yes", "profile", "serve", QWEN, "--slot", 1, "-d", "--ctx-size", 8192,
                 config=self.config, timeout=240)
        self.status("ps-daemon", QWEN, "llama-server", "pid-file")
        self.cli("daemon-stop", "--yes", "profile", "stop", QWEN, config=self.config)
        require(not self.healthy(self.port), "daemon stop left the endpoint healthy")

    def restore(self):
        if (UNIT_DIR / self.strata).exists():
            self.systemctl("stop", self.strata)
            self.systemctl("disable", self.strata)
        self.systemctl("stop", self.unit)
        if self.healthy(self.port):
            self.cli("restore-stop-daemon", "--yes", "profile", "stop", QWEN, config=self.config)
        for unit in (self.unit, self.strata):
            source = self.backup / unit
            if source.exists():
                shutil.copy2(source, UNIT_DIR / unit)
            elif (UNIT_DIR / unit).exists():
                (UNIT_DIR / unit).unlink()
        for path, source in self.runtime_backup.items():
            if source.exists():
                shutil.copy2(source, path)
            elif path.exists():
                path.unlink()
        if self.strata_dir_mode is not None:
            self.strata_dir.chmod(self.strata_dir_mode)
        elif self.strata_dir.is_dir() and not any(self.strata_dir.iterdir()):
            self.strata_dir.rmdir()
        self.systemctl("daemon-reload")
        self.systemctl("enable", "--now", self.unit)
        deadline = time.monotonic() + 120
        while time.monotonic() < deadline and not self.healthy(self.port):
            time.sleep(1)
        require(self.healthy(self.port) and self.healthy(self.other_port), "baseline endpoints did not recover")
        require(self.systemctl("is-enabled", self.unit) == "enabled" and
                self.systemctl("is-enabled", self.strata, check=False) in ("disabled", "not-found", ""),
                "baseline enablement was not restored")
        for unit in (self.unit, self.strata):
            source, current = self.backup / unit, UNIT_DIR / unit
            require(source.exists() == current.exists() and
                    (not source.exists() or source.read_bytes() == current.read_bytes()), f"{unit} was not restored")
        for path, source in self.runtime_backup.items():
            require(source.exists() == path.exists() and
                    (not source.exists() or source.read_bytes() == path.read_bytes()), f"{path} was not restored")
        self.status("restored-ps", QWEN, "llama-server")
        self.unchanged()

    def live(self):
        if not self.case("live preflight", self.live_preflight):
            return
        try:
            for profile, backend in ((VLLM, "vllm"), (STRATA, "strata"), (QWEN, "llama-server")):
                if not self.case(f"SM-05 switch {backend}", functools.partial(self.switch, profile, backend)):
                    return
                self.case(f"SM-06 benchmark/perf {backend}", functools.partial(self.measure, profile, backend))
            self.case("SM-07 benchmark readers", self.readers)
            if not self.case("SM-08 failed-start rollback", self.rollback):
                return
            self.case("SM-09 sweep JSON", lambda: self.sweep("json"))
            self.case("SM-09 sweep CSV", lambda: self.sweep("csv"))
            self.case("SM-13 interrupt and resume", self.interrupt)
            self.case("SM-13 retry failed benchmark", self.retry_failed)
            self.case("SM-14 named stop and daemon serve", self.daemon)
        finally:
            self.case("SM-10 restore original services", self.restore)

    def live_preflight(self):
        self.unchanged(all_pids=True)
        self.status("live-preflight", QWEN, "llama-server")
        require(self.healthy(self.other_port), "the neighboring slot is not healthy")
        for unit in (self.unit, self.strata):
            path = UNIT_DIR / unit
            require(not path.is_symlink() and (not path.exists() or path.is_file()),
                    f"unexpected unit file: {path}")
        require((self.backup / self.unit).is_file() and self.systemctl("is-enabled", self.unit) == "enabled",
                "slot 1 must start as the enabled Qwen systemd service")
        require(self.initial_pids[self.strata] in ("", "0")
                and self.systemctl("is-enabled", self.strata, check=False) in ("disabled", "not-found", ""),
                "slot 1 Strata service must start inactive and disabled")
        state = HOME / ".local/state/auriga"
        require((state / f"locks/port-{self.port}.lock").is_file(),
                "slot lock must already exist; start the baseline with Auriga before running live smoke")
        self.strata_dir = state / "strata"
        self.strata_dir_mode = stat.S_IMODE(self.strata_dir.stat().st_mode) if self.strata_dir.exists() else None
        paths = [self.strata_dir / f"{self.port}{suffix}"
                 for suffix in (f"-{STRATA}.json", f"-{STRATA}.runtime.json", ".profile")]
        paths.extend(Path(f"/tmp/auriga-llama-server-{self.port}.{extension}") for extension in ("pid", "profile"))
        self.runtime_backup = {}
        for path in paths:
            require(not path.is_symlink() and (not path.exists() or path.is_file()),
                    f"unexpected runtime file: {path}")
            backup = self.backup / path.name
            self.runtime_backup[path] = backup
            if path.exists():
                shutil.copy2(path, backup)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, default=HOME / "bin/auriga")
    parser.add_argument("--expect-commit", help="Require this commit as reported by auriga version")
    parser.add_argument("--live", action="store_true", help="Allow slot 1 service replacement, rollback and sweep")
    args = parser.parse_args()
    os.umask(0o077)

    def terminate(_signal, _frame):
        raise KeyboardInterrupt

    for signum in (signal.SIGHUP, signal.SIGTERM):
        signal.signal(signum, terminate)
    try:
        with tempfile.TemporaryDirectory(prefix="auriga-smoke-") as directory:
            return run_smoke(args, Path(directory))
    except KeyboardInterrupt:
        return 130
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError, yaml.YAMLError) as error:
        print(f"auriga-smoke: {error}", file=sys.stderr)
        return 1


def run_smoke(args, directory):
    with CONFIG.open("rb") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as error:
            raise RuntimeError("another smoke run holds the configuration lock") from error
        smoke = Smoke(args.binary.expanduser().resolve(), directory)
        smoke.prepare()
        try:
            baseline_ok = smoke.case("SM-01 installed identity and status", lambda: smoke.identity(args.expect_commit))
            smoke.case("SM-02 catalogs and validation", smoke.catalogs)
            if baseline_ok:
                baseline_ok = smoke.case("SM-03 dry runs", smoke.previews)
                if baseline_ok:
                    baseline_ok = smoke.case("SM-04 refusal checks", smoke.refusals)
            smoke.case("SM-11 isolated config and prune", smoke.assets)
            smoke.case("SM-11 model setup/sync download and dry run", smoke.downloads)
            smoke.case("SM-11 isolated Ollama lifecycle", smoke.ollama)
            smoke.case("SM-12 download, sweep template and completions", smoke.utilities)
            smoke.case("ps watch and SIGINT", smoke.watch)
            if args.live and baseline_ok:
                smoke.live()
            else:
                smoke.record("SM-05–10, SM-13–14 live workflow", "SKIP",
                             "requires --live and passing safety checks")
        finally:
            summary = ", ".join(f"{smoke.results.count(status)} {status}" for status in ("PASS", "FAIL", "SKIP"))
            print(summary, flush=True)
        return int("FAIL" in smoke.results)


if __name__ == "__main__":
    sys.exit(main())
