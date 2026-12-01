"""Offline contracts for the realtime benchmark. No Docker, TeX, or network calls."""

import argparse
from contextlib import redirect_stdout
import hashlib
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import importlib.util
import io
import json
import shlex
import subprocess
import sys
from pathlib import Path
import struct
import tempfile
import threading
import time
import types
import unittest
from unittest.mock import patch
import zlib


SCRIPT = Path(__file__).with_name("realtime-diagnostics.py")
SPEC = importlib.util.spec_from_file_location("realtime_diagnostics", SCRIPT)
DIAG = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(DIAG)
IMAGE = "localhost:5000/diagnostics@sha256:" + "a" * 64


def timing(event, **fields):
    return {"event": event, "session_id": "session", "ok": True, **fields}


def joined_fixture():
    # Three revisions admitted; the middle one is cancelled while pending.
    events = [timing("commit", revision=revision, job_id=f"job-{revision}", attempt=revision)
              for revision in (2, 3, 4)]
    events += [timing("submit_start", attempt=attempt, time_ns=stamp)
               for attempt, stamp in ((2, 100), (3, 200), (4, 350), (5, 400))]
    events += [timing("capture", attempt=4, duration_ns=2_000_000),
               timing("download_publish", job_id="job-4", duration_ns=9_000_000)]
    sample = {"status": "succeeded", "workload": "burst", "before_revision": 1,
              "saves": [{"time_ns": 100}, {"time_ns": 200}, {"time_ns": 300}], "published": {"time_ns": 500},
              "last_save_to_preview_ms": 20, "first_save_to_preview_ms": 40,
              "job": {"id": "job-4", "revision": 4, "result": {"workspaceReuse": True}}}
    case = {"case": "tiny-150-reuse", "fixture": "tiny", "debounce_ms": 150, "mode": "reuse",
            "session_id": "session", "samples": [sample], "cli_events": events, "cli_log_complete": True}
    server = [{"msg": message, "job_id": identifier, "session_id": "session", "revision": int(identifier[-1]), "execution_ms": 12, "compile_runner_ms": 10}
              for identifier in ("job-2", "job-4") for message in ("compile job started", "compile job stages")]
    # Retry diagnostics for the same job must never invent another submitted/executed job.
    server += [{"msg": "compile job stages", "job_id": "job-4", "session_id": "session", "revision": 4, "execution_ms": 15, "compile_runner_ms": 11}]
    return case, server


class StatisticsTests(unittest.TestCase):
    def test_percentiles_use_median_and_nearest_rank(self):
        self.assertIsNone(DIAG.percentile_summary([]))
        self.assertEqual(DIAG.percentile_summary([3]), {"n": 1, "p50": 3, "p95": 3})
        self.assertEqual(DIAG.percentile_summary(list(range(20, 0, -1))), {"n": 20, "p50": 10.5, "p95": 19})

    def test_event_parser_keeps_unrelated_output_and_reports_bad_diagnostics(self):
        events, errors = DIAG.read_events("human output\nrealtime_diagnostics {\"event\":\"capture\"}\n"
                                         "realtime_diagnostics broken\nrealtime_diagnostics {broken}\n", DIAG.DIAGNOSTIC_PREFIX)
        self.assertEqual(events, [{"event": "capture"}])
        self.assertEqual(len(errors), 2)
        self.assertTrue(errors[0].startswith("line 3:"))

    def test_joins_distinguish_unique_submissions_executions_and_attempts(self):
        case, server = joined_fixture()
        self.assertEqual(DIAG.enrich_samples([case], server, server_logs_complete=True), [])
        sample = case["samples"][0]
        self.assertEqual(sample["admitted_job_ids"], ["job-2", "job-3", "job-4"])
        self.assertEqual(sample["executed_job_ids"], ["job-2", "job-4"])
        self.assertEqual((sample["submit_count"], sample["execution_count"], sample["submit_attempt_count"]), (3, 2, 4))
        self.assertEqual(sample["client_ms"]["capture"], 2)
        self.assertEqual(sample["server_ms"]["execution_ms"], 15)
        row, = DIAG.summarize([case])
        self.assertEqual((row["submit_count_total"], row["execution_count_total"], row["workspace_reuse_total"]), (3, 2, 1))
        self.assertEqual(row["client_ms"]["download_publish"], {"n": 1, "p50": 9, "p95": 9})

    def test_missing_timings_are_not_reported_as_zero_execution(self):
        case, _ = joined_fixture()
        errors = DIAG.enrich_samples([case], [], server_logs_complete=True)
        self.assertIn("missing execution diagnostics", errors[0])
        self.assertIn("analysis_error", case["samples"][0])
        row, = DIAG.summarize([case])
        self.assertEqual((row["n"], row["analyzed_samples"]), (1, 0))
        self.assertIsNone(row["execution_count_per_sample"])
        self.assertEqual(row["last_save_to_preview_ms"]["n"], 1)

    def test_failed_sample_counts_unknown_when_server_log_is_unavailable(self):
        case, _ = joined_fixture()
        sample = case["samples"][0]
        sample.update(status="failed", ended={"time_ns": 500})
        sample.pop("job")
        self.assertTrue(DIAG.enrich_samples([case], [], server_logs_complete=False))
        self.assertEqual(sample["submit_count"], 3)
        self.assertIsNone(sample["execution_count"])
        self.assertEqual(sample["counts_status"], "partial")
        row, = DIAG.summarize([case])
        self.assertEqual((row["n"], row["failed_samples"], row["counted_samples"]), (0, 1, 0))
        self.assertIsNone(row["execution_count_total"])

    def test_failed_sample_still_counts_unique_admitted_and_executed_jobs(self):
        case, server = joined_fixture()
        sample = case["samples"][0]
        sample.update(status="failed", ended={"time_ns": 500})
        sample.pop("job")
        self.assertEqual(DIAG.enrich_samples([case], server, server_logs_complete=True), [])
        row, = DIAG.summarize([case])
        self.assertEqual((row["counted_samples"], row["submit_count_total"], row["execution_count_total"]), (1, 3, 2))
        self.assertIsNone(row["last_save_to_preview_ms"])
        case["cli_log_complete"] = False
        self.assertTrue(DIAG.enrich_samples([case], server, server_logs_complete=True))
        self.assertIsNone(sample["submit_count"])

    def test_conflicting_revision_and_cross_session_stages_fail_join(self):
        case, server = joined_fixture()
        case["cli_events"].append(timing("commit", revision=4, job_id="other", attempt=4))
        errors = DIAG.enrich_samples([case], server, server_logs_complete=True)
        self.assertIn("conflicting jobs", errors[0])
        case, server = joined_fixture()
        server[-1]["session_id"] = "unrelated-session"
        errors = DIAG.enrich_samples([case], server, server_logs_complete=True)
        self.assertIn("different session", errors[0])
        self.assertEqual(case["samples"][0]["counts_status"], "partial")


class FixtureTests(unittest.TestCase):
    def test_snapshot_identity_matches_canonical_server_json(self):
        payload = b"document"
        canonical = ('{"ownerId":"static","projectId":"paper","files":[{"path":"main.tex","sha256":"'
                     + hashlib.sha256(payload).hexdigest() + '","size":8}]}').encode()
        self.assertEqual(DIAG.snapshot_id("paper", [], payload), "src_" + hashlib.sha256(canonical).hexdigest()[:32])
        self.assertIn(b"backend=biber", DIAG.source("Marker", True))
        self.assertNotIn(b"biblatex", DIAG.source("Marker", False))

    def test_graphic_is_valid_deterministic_png(self):
        image = DIAG.png_asset()
        self.assertEqual(image[:8], b"\x89PNG\r\n\x1a\n")
        self.assertGreater(len(image), 3_000_000)
        self.assertEqual(image, DIAG.png_asset())
        offset, compressed = 8, b""
        while offset < len(image):
            length, = struct.unpack(">I", image[offset:offset + 4])
            kind, content = image[offset + 4:offset + 8], image[offset + 8:offset + 8 + length]
            checksum, = struct.unpack(">I", image[offset + 8 + length:offset + 12 + length])
            self.assertEqual(checksum, zlib.crc32(kind + content))
            if kind == b"IHDR":
                self.assertEqual(struct.unpack(">II", content[:8]), (1024, 1024))
            if kind == b"IDAT":
                compressed += content
            offset += length + 12
        self.assertEqual(len(zlib.decompress(compressed)), 1024 * (1024 * 3 + 1))

    def test_inputs_reject_tags_and_unbounded_samples(self):
        self.assertEqual(DIAG.pinned_image(IMAGE), IMAGE)
        for value in ("example:latest", "example@sha256:abc", "--bad@sha256:" + "a" * 64):
            with self.assertRaises(argparse.ArgumentTypeError):
                DIAG.pinned_image(value)
        for value in ("0", "1", "51", "-2"):
            with self.assertRaises(argparse.ArgumentTypeError):
                DIAG.sample_count(value)
        self.assertEqual(DIAG.sample_count("50"), 50)


class FailureRetentionTests(unittest.TestCase):
    def test_docker_timeout_never_exposes_command_credentials(self):
        command = ["docker", "run", "-e", "LATEXMK_API_TOKEN=private-token"]
        expired = DIAG.subprocess.TimeoutExpired(command, 30)
        with patch.object(DIAG.subprocess, "run", side_effect=expired) as run:
            with self.assertRaisesRegex(RuntimeError, "docker run timed out after 30 seconds") as raised:
                DIAG.docker(*command[1:])
        self.assertNotIn("private-token", str(raised.exception))
        self.assertEqual(run.call_args.kwargs["timeout"], 30)

    def test_failed_case_keeps_completed_and_partial_samples_and_log(self):
        class Process:
            returncode = None

            def poll(self):
                return self.returncode

            def send_signal(self, _signal):
                self.returncode = 0

            def wait(self, **_kwargs):
                self.returncode = 0

        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            args = types.SimpleNamespace(output=output, cli=Path("fixture-cli"), expected_commit=None)
            case = {"case": "tiny-500-fresh", "fixture": "tiny", "debounce_ms": 500, "mode": "fresh",
                    "block": 1, "run_index": 1, "sample_count": 2, "project_id": "paper", "log": "case.log", "samples": []}
            publication_count = 0
            latest = {}

            def publication(_process, _output, expected, _marker, _pointer=None):
                nonlocal publication_count
                publication_count += 1
                if publication_count == 3:
                    raise TimeoutError("fixture final save timed out")
                latest.update(id="job", revision=publication_count, status="succeeded", snapshotId=expected,
                              sessionId="session", projectId="paper", result={"success": True})
                return ({"sessionId": "session", "revision": publication_count, "jobId": "job"},
                        output / "current.json", {"monotonic_ns": DIAG.time.monotonic_ns(), "time_ns": DIAG.time.time_ns()})

            def popen(*_args, **kwargs):
                kwargs["stdout"].write(DIAG.DIAGNOSTIC_PREFIX + '{"event":"fixture"}\n')
                return Process()

            checkpoints = []

            def checkpoint():
                checkpoints.append(json.loads(json.dumps(case)))
                DIAG.write_json(output / "partial.json", case)

            with patch.object(DIAG.subprocess, "run"), patch.object(DIAG.subprocess, "Popen", side_effect=popen), \
                    patch.object(DIAG, "wait_publication", side_effect=publication), patch.object(DIAG, "api", side_effect=lambda *_: dict(latest)), \
                    redirect_stdout(io.StringIO()):
                with self.assertRaisesRegex(TimeoutError, "fixture final save"):
                    DIAG.collect_case(args, case, "http://unused", "private-token", b"", checkpoint)
            saved = json.loads((output / "partial.json").read_text())
            self.assertEqual(saved["status"], "failed")
            self.assertEqual([sample["status"] for sample in saved["samples"]], ["succeeded", "failed"])
            self.assertTrue(all(len(sample["saves"]) == 1 for sample in saved["samples"]))
            self.assertEqual(saved["cli_events"], [{"event": "fixture"}])
            self.assertIn("fixture", (output / "case.log").read_text())
            saves = [json.loads(line) for line in (output / "samples.jsonl").read_text().splitlines()]
            self.assertEqual([record["sample"] for record in saves], [1, 2])
            self.assertFalse(any(sample["status"] == "running" and sample["saves"]
                                 for snapshot in checkpoints for sample in snapshot["samples"]))

    def test_failed_run_keeps_raw_report_server_log_and_cleans_namespace(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            args = types.SimpleNamespace(output=output, image=IMAGE, base_image=IMAGE, cli=output / "cli", samples=2, expected_commit=None)
            calls = []
            server_log = '{"msg":"compile job started","job_id":"fixture-job"}'

            def docker(*command, **_kwargs):
                calls.append(command)
                if command[:2] == ("image", "inspect"):
                    return '[{"Id":"sha256:fixture"}]'
                if command[0] == "info":
                    return '{"ServerVersion":"fixture","Secret":"must-not-be-recorded"}'
                if command[0] == "port":
                    return "127.0.0.1:12345"
                if command[0] == "inspect":
                    return '{"Status":"exited","Running":false,"ExitCode":0,"OOMKilled":false}'
                if command[0] == "logs":
                    return server_log
                if command[0] == "ps":
                    return "worker-a\nworker-b" if "label=latexmk.runner.namespace=" in command[-1] else "controller-id"
                return ""

            def collect(_args, case, _base, _token, _asset, checkpoint):
                case.update(status="failed", error="fixture failure")
                case["samples"].append({"workload": "single", "status": "failed", "saves": [{"time_ns": 123}]})
                checkpoint()
                raise RuntimeError("fixture failure")

            metadata = {"commit": "fixture-commit", "image": IMAGE, "base_image": IMAGE,
                        "host": {"system": "Fixture", "machine": "test"}, "runner": {}}
            with patch.object(DIAG, "docker", side_effect=docker), patch.object(DIAG, "metadata", return_value=metadata), \
                    patch.object(DIAG, "wait_ready", return_value={}), patch.object(DIAG, "png_asset", return_value=b""), \
                    patch.object(DIAG, "collect_case", side_effect=collect), redirect_stdout(io.StringIO()):
                self.assertEqual(DIAG.run_benchmark(args), 1)
            raw = json.loads((output / "raw.json").read_text())
            self.assertEqual(raw["status"], "failed")
            self.assertEqual(len(raw["cases"][0]["samples"]), 1)
            self.assertIn("fixture failure", (output / "summary.md").read_text())
            self.assertEqual((output / "server.log").read_text().strip(), server_log)
            self.assertNotIn("Secret", raw["metadata"]["docker"])
            self.assertIn(("rm", "--force", "-v", "worker-a", "worker-b"), calls)
            self.assertLess(next(i for i, call in enumerate(calls) if call[0] == "stop"),
                            next(i for i, call in enumerate(calls) if call[0] == "logs"))
            self.assertTrue(any(command[0] == "rm" and "-v" in command for command in calls))
            self.assertFalse(any(command[0] in ("pull", "push", "login") for command in calls))

    def test_output_reuse_is_rejected_without_destroying_old_results(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            (output / "build-cli.log").write_text("CI build log")
            DIAG.prepare_output(output)
            (output / "raw.json").write_text("previous results")
            with self.assertRaisesRegex(RuntimeError, "earlier benchmark results"):
                DIAG.prepare_output(output)
            self.assertEqual((output / "raw.json").read_text(), "previous results")

    def test_metadata_failure_retains_raw_report_without_starting_docker(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            args = types.SimpleNamespace(output=output, image=IMAGE, base_image=None, expected_commit=None)
            with patch.object(DIAG, "metadata", side_effect=RuntimeError("missing CLI")), \
                    patch.object(DIAG, "docker") as docker, redirect_stdout(io.StringIO()):
                self.assertEqual(DIAG.run_benchmark(args), 1)
            docker.assert_not_called()
            raw = json.loads((output / "raw.json").read_text())
            self.assertEqual(raw["status"], "failed")
            self.assertIn("missing CLI", (output / "summary.md").read_text())

    def test_successful_docker_json_keeps_stderr_warnings_separate(self):
        result = DIAG.subprocess.CompletedProcess([], 0, '{"ServerVersion":"fixture"}', "warning on stderr")
        with patch.object(DIAG.subprocess, "run", return_value=result):
            self.assertEqual(json.loads(DIAG.docker("info"))["ServerVersion"], "fixture")
            self.assertIn("warning on stderr", DIAG.docker("logs", "fixture", merge_output=True))

    def test_corrupt_raw_cleanup_discovers_labels_and_continues_after_worker_error(self):
        namespace = "latexmk-realtime-diagnostics-fixture"
        calls = []

        def docker(*command, **_kwargs):
            calls.append(command)
            if command[0] == "inspect":
                return namespace
            if command[0] == "ps":
                if "latexmk.runner.namespace=" in command[-1]:
                    raise RuntimeError("worker lookup timed out")
                return "controller-id"
            return ""

        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            (output / "raw.json").write_text("{corrupt")
            with patch.object(DIAG, "docker", side_effect=docker):
                errors = DIAG.cleanup_run(output, "fixture-run")
        self.assertTrue(any("read cleanup metadata" in error for error in errors))
        self.assertTrue(any("worker lookup" in error for error in errors))
        self.assertIn(("rm", "--force", "-v", "controller-id"), calls)

    def test_expected_commit_checks_the_actual_cli_binary(self):
        commit = "a" * 40
        with tempfile.TemporaryDirectory() as directory:
            cli = Path(directory) / "cli"
            cli.write_bytes(b"fixture binary")
            args = types.SimpleNamespace(cli=cli, image=IMAGE, base_image=IMAGE, samples=2, expected_commit=commit)
            values = [DIAG.subprocess.CompletedProcess([], 0, commit + "\n", ""),
                      DIAG.subprocess.CompletedProcess([], 0, "latexmk fixture\ncommit: " + commit + "\n", "")]
            with patch.object(DIAG.subprocess, "run", side_effect=values):
                metadata = DIAG.metadata(args)
            self.assertEqual(metadata["cli"]["commit"], commit)
            self.assertEqual(metadata["cli"]["sha256"], hashlib.sha256(b"fixture binary").hexdigest())
            values[1] = DIAG.subprocess.CompletedProcess([], 0, "commit: wrong\n", "")
            with patch.object(DIAG.subprocess, "run", side_effect=values):
                with self.assertRaisesRegex(RuntimeError, "CLI commit differs"):
                    DIAG.metadata(args)

    def test_stop_success_does_not_hide_abnormal_controller_exit(self):
        case_data, server = joined_fixture()
        case_data["samples"][0].update(status="failed", ended={"time_ns": 500})
        case_data["samples"][0].pop("job")
        metadata = {"commit": "fixture", "image": IMAGE, "base_image": IMAGE,
                    "host": {"system": "Fixture", "machine": "test"}, "runner": {}}

        def docker(*command, **_kwargs):
            if command[:2] == ("image", "inspect"):
                return '[{"Id":"sha256:fixture"}]'
            if command[0] == "info":
                return "{}"
            if command[0] == "port":
                return "127.0.0.1:12345"
            if command[0] == "inspect":
                return '{"Status":"exited","Running":false,"ExitCode":137,"OOMKilled":true}'
            if command[0] == "logs":
                return "\n".join(json.dumps(event) for event in server)
            return ""

        def collect(_args, case, _base, _token, _asset, checkpoint):
            case.update(case_data)
            checkpoint()
            raise TimeoutError("sample timed out")

        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            args = types.SimpleNamespace(output=output, image=IMAGE, base_image=IMAGE, cli=output / "cli", samples=2, expected_commit=None)
            with patch.object(DIAG, "docker", side_effect=docker), patch.object(DIAG, "metadata", return_value=metadata), \
                    patch.object(DIAG, "wait_ready", return_value={}), patch.object(DIAG, "png_asset", return_value=b""), \
                    patch.object(DIAG, "collect_case", side_effect=collect), redirect_stdout(io.StringIO()):
                self.assertEqual(DIAG.run_benchmark(args), 1)
            raw = json.loads((output / "raw.json").read_text())
        self.assertFalse(raw["server_logs_complete"])
        self.assertIsNone(raw["cases"][0]["samples"][0]["execution_count"])
        self.assertTrue(any("controller exited abnormally" in error for error in raw["errors"]))


class WorkflowContractTests(unittest.TestCase):
    def test_explicit_bash_fails_a_python_pipeline_even_when_tee_succeeds(self):
        workflow = (SCRIPT.parent.parent / ".github/workflows/realtime-diagnostics.yml").read_text()
        self.assertRegex(workflow, r"defaults:\n\s+run:\n\s+shell: bash")
        command = shlex.quote(sys.executable) + " -c 'raise SystemExit(7)' | tee failure.log"
        with tempfile.TemporaryDirectory() as directory:
            masked = subprocess.run(["bash", "-e", "-c", command], cwd=directory, capture_output=True)
            checked = subprocess.run(["bash", "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", command],
                                     cwd=directory, capture_output=True)
            self.assertTrue((Path(directory) / "failure.log").exists())
        self.assertEqual(masked.returncode, 0)
        self.assertEqual(checked.returncode, 7)

    def test_terminal_contract_rejects_false_green_and_missing_samples(self):
        metadata = {"commit": "commit", "cli": {"commit": "commit"}, "server": {"commit": "commit"},
                    "image_details": {"labels": {"org.opencontainers.image.revision": "commit"}}}
        sample = {"status": "succeeded", "counts_status": "complete"}
        raw = {"status": "succeeded", "errors": [], "server_logs_complete": True, "metadata": metadata,
               "cases": [{"status": "succeeded", "samples": [dict(sample), dict(sample)]} for _ in range(16)],
               "summaries": [{"n": 2, "counted_samples": 2, "analyzed_samples": 2} for _ in range(16)]}
        DIAG.require_complete_report(raw, 2, "commit")
        raw["status"], raw["errors"] = "failed", ["CLI exited with status 2"]
        with self.assertRaisesRegex(ValueError, "did not complete successfully"):
            DIAG.require_complete_report(raw, 2, "commit")
        raw["status"], raw["errors"] = "succeeded", []
        raw["cases"][0]["samples"] = []
        with self.assertRaisesRegex(ValueError, "complete 16-condition"):
            DIAG.require_complete_report(raw, 2, "commit")

    def test_benchmark_is_manual_and_loopback_only(self):
        workflow = (SCRIPT.parent.parent / ".github/workflows/realtime-diagnostics.yml").read_text()
        self.assertIn("  workflow_dispatch:", workflow)
        self.assertNotRegex(workflow, r"(?m)^  (push|pull_request|schedule|workflow_call):")
        self.assertNotIn("packages: write", workflow)
        self.assertNotIn("docker login", workflow)
        self.assertNotIn("promote", workflow)
        self.assertIn('candidate="localhost:5000/', workflow)
        self.assertIn('--publish 127.0.0.1:5000:5000', workflow)
        self.assertIn('docker rm --force -v "$REGISTRY"', workflow)
        self.assertEqual(workflow.count("docker build --"), 1)
        self.assertIn('--expected-commit "$GITHUB_SHA"', workflow)
        self.assertIn('org.opencontainers.image.revision=$revision', workflow)
        self.assertIn('revision="$GITHUB_SHA"', workflow)
        self.assertIn('revision="$BASELINE_COMMIT"', workflow)
        self.assertIn('--baseline-checkout dist/diagnostic-baseline', workflow)
        self.assertIn('scripts/realtime-e2e.py --image "$DIAGNOSTIC_IMAGE"', workflow)
        self.assertIn('|| cleanup_status=1', workflow)
        self.assertGreater(workflow.index('exit "$cleanup_status"'), workflow.index('docker rm --force -v "$REGISTRY"'))
        self.assertIn("if: always()", workflow)
        self.assertIn("actions/upload-artifact@", workflow)


class HTTPProxyTests(unittest.TestCase):
    def test_counts_strip_ids_and_queries_and_exclude_management_requests(self):
        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_args):
                pass

            def do_GET(self):
                payload = b"complete result"
                self.send_response(200)
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

            def do_PUT(self):
                payload = self.rfile.read(int(self.headers["Content-Length"]))
                self.send_response(200)
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

        upstream = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        worker = threading.Thread(target=upstream.serve_forever, daemon=True)
        worker.start()
        base = f"http://127.0.0.1:{upstream.server_port}"
        proxy = DIAG.DiagnosticProxy(base, 20)
        try:
            direct = http.client.HTTPConnection("127.0.0.1", upstream.server_port)
            direct.request("GET", "/management-only")
            self.assertEqual(direct.getresponse().read(), b"complete result")
            direct.close()
            connection = http.client.HTTPConnection("127.0.0.1", proxy.server.server_port)
            started = time.monotonic()
            connection.request("GET", "/v1/jobs/private-id/result?secret=hidden", headers={"Authorization": "Bearer private-token"})
            self.assertEqual(connection.getresponse().read(), b"complete result")
            self.assertGreaterEqual(time.monotonic() - started, 0.020)
            connection.close()
            connection = http.client.HTTPConnection("127.0.0.1", proxy.server.server_port)
            connection.request("PUT", "/v1/uploads/anything/blobs/digest", body=iter([b"abc", b"def"]), encode_chunked=True)
            self.assertEqual(connection.getresponse().read(), b"abcdef")
            connection.close()
        finally:
            proxy.close()
            upstream.shutdown()
            upstream.server_close()
            worker.join(timeout=2)
        self.assertEqual(proxy.errors, [])
        self.assertEqual([event["route"] for event in proxy.events], ["/v1/jobs/:id/result", "/v1/uploads/:id/blobs/:digest"])
        recorded = json.dumps(proxy.events)
        self.assertNotIn("private", recorded)
        self.assertNotIn("hidden", recorded)
        self.assertNotIn("management", recorded)
        sample = {"saves": [{"monotonic_ns": proxy.events[0]["monotonic_ns"]}],
                  "published": {"monotonic_ns": proxy.events[-1]["ended"]["monotonic_ns"]}}
        DIAG.enrich_http([{"samples": [sample]}], proxy.events)
        self.assertEqual(sample["http_count"], 2)
        self.assertEqual(sample["http_counts"]["GET /v1/jobs/:id/result"], 1)

    def test_sse_is_streamed_before_eof_and_shutdown_drains_the_handler(self):
        release = threading.Event()

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_args):
                pass

            def do_GET(self):
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.end_headers()
                self.wfile.write(b"data: first\n\n")
                self.wfile.flush()
                release.wait(timeout=5)

        upstream = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        upstream.daemon_threads = True
        worker = threading.Thread(target=upstream.serve_forever, daemon=True)
        worker.start()
        proxy = DIAG.DiagnosticProxy(f"http://127.0.0.1:{upstream.server_port}")
        connection = http.client.HTTPConnection("127.0.0.1", proxy.server.server_port, timeout=2)
        try:
            connection.request("GET", "/v1/sessions/session/events")
            response = connection.getresponse()
            self.assertEqual(response.read1(13), b"data: first\n\n")
            self.assertFalse(release.is_set())
            proxy.close()
            self.assertFalse(proxy.connections)
            self.assertEqual(proxy.errors, [])
        finally:
            release.set()
            connection.close()
            upstream.shutdown()
            upstream.server_close()
            worker.join(timeout=2)


class ComparisonTests(unittest.TestCase):
    def complete_comparison(self):
        raw = {"status": "succeeded", "errors": [], "metadata": {"base_image": IMAGE},
               "comparison": {"baseline_image": IMAGE, "candidate_image": IMAGE},
               "runs": [], "summaries": [{"n": 4} for _ in range(32)]}
        for block in (1, 2):
            for variant in ("baseline", "candidate"):
                for delay in (0, 80):
                    sample = {"status": "succeeded", "counts_status": "complete", "http_count": 1,
                              "http_counts": {"GET /v1/jobs/:id/result": 1},
                              "isolated_attempts": [{"cleanup_attempted": variant == "baseline", "docker_succeeded": True,
                                                     **{key: 0 for key in DIAG.ISOLATED_STAGES}}]}
                    row = {"n": 2, "counted_samples": 2, "analyzed_samples": 2, "http_requests": {"n": 2},
                           "server_ms": {"isolated_" + key.removesuffix("_ns") + "_ms": {"n": 2} for key in DIAG.ISOLATED_STAGES}}
                    report = {"status": "succeeded", "errors": [], "server_logs_complete": True,
                              "metadata": {"focused": True, "image": IMAGE, "base_image": IMAGE, "commit": variant,
                                           "cli": {"commit": variant}, "server": {"commit": variant},
                                           "image_details": {"labels": {"org.opencontainers.image.revision": variant}}},
                              "cases": [{"status": "succeeded", "samples": [sample, sample]} for _ in range(8)],
                              "summaries": [row for _ in range(8)]}
                    raw["runs"].append({"block": block, "variant": variant, "response_delay_ms": delay, "report": report})
        return json.loads(json.dumps(raw))

    def test_comparison_requires_http_phase_and_provenance_evidence(self):
        raw = self.complete_comparison()
        DIAG.require_complete_comparison(raw, 4, "baseline", "candidate")
        first = raw["runs"][0]["report"]
        del first["cases"][0]["samples"][0]["http_count"]
        with self.assertRaisesRegex(ValueError, "complete HTTP"):
            DIAG.require_complete_comparison(raw, 4, "baseline", "candidate")
        raw = self.complete_comparison()
        del raw["runs"][0]["report"]["cases"][0]["samples"][0]["isolated_attempts"][0]["cleanup_attempted"]
        with self.assertRaisesRegex(ValueError, "attempt measurements"):
            DIAG.require_complete_comparison(raw, 4, "baseline", "candidate")
        raw = self.complete_comparison()
        raw["runs"][0]["report"]["metadata"]["server"]["commit"] = "wrong"
        with self.assertRaisesRegex(ValueError, "provenance"):
            DIAG.require_complete_comparison(raw, 4, "baseline", "candidate")
        raw = self.complete_comparison()
        raw["runs"][0]["response_delay_ms"] = 80
        with self.assertRaisesRegex(ValueError, "cover every variant"):
            DIAG.require_complete_comparison(raw, 4, "baseline", "candidate")

    def test_isolated_phase_joins_preserve_zero_cleanup(self):
        case, server = joined_fixture()
        attempt = {"msg": "isolated compile stages", "job_id": "job-4", "attempt_id": "job-4",
                   "cleanup_attempted": False, "docker_succeeded": True,
                   **{key: 0 if key == "cleanup_ns" else 2_000_000 for key in DIAG.ISOLATED_STAGES}}
        server.append(attempt)
        self.assertEqual(DIAG.enrich_samples([case], server, server_logs_complete=True), [])
        self.assertEqual(case["samples"][0]["isolated_attempts"], [attempt])
        row, = DIAG.summarize([case])
        self.assertEqual(row["server_ms"]["isolated_cleanup_ms"], {"n": 1, "p50": 0, "p95": 0})

    def test_comparison_reverses_arms_and_checks_each_checkout_provenance(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            args = types.SimpleNamespace(output=output, image=IMAGE, base_image=IMAGE, cli=output / "candidate-cli",
                                         baseline_image=IMAGE, baseline_cli=output / "baseline-cli",
                                         baseline_checkout=output / "baseline-checkout", source_checkout=None,
                                         baseline_commit="baseline", expected_commit="candidate", samples=2)
            calls = []

            def run(measurement):
                calls.append((measurement.variant, measurement.response_delay_ms, measurement.samples,
                              measurement.expected_commit, measurement.source_checkout))
                measurement.output.mkdir()
                DIAG.write_json(measurement.output / "raw.json", {
                    "metadata": {"host": {"system": "fixture", "machine": "test"}, "runner": {}}, "cases": []})
                return 0

            with patch.object(DIAG, "run_benchmark", side_effect=run), patch.object(DIAG, "require_complete_report") as validate, \
                    patch.object(DIAG, "require_complete_comparison"), patch.object(DIAG, "summarize", return_value=[]), \
                    redirect_stdout(io.StringIO()):
                self.assertEqual(DIAG.run_comparison(args), 0)
            first = [(variant, delay) for variant, delay, *_ in calls[:4]]
            self.assertEqual(first, [("baseline", 0), ("candidate", 0), ("baseline", 80), ("candidate", 80)])
            self.assertEqual([(variant, delay) for variant, delay, *_ in calls[4:]], list(reversed(first)))
            self.assertTrue(all(count == 1 for _, _, count, *_ in calls))
            for variant, _delay, _count, commit, checkout in calls:
                self.assertEqual(commit, variant)
                self.assertEqual(checkout, args.baseline_checkout if variant == "baseline" else None)
            self.assertEqual(validate.call_count, 8)


if __name__ == "__main__":
    unittest.main()
