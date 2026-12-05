"""Exercise the actual packaged extension through the public Vilox CLI."""

from pathlib import Path
import base64
import json
import http.server
import threading
import subprocess
import sys
import tempfile
import unittest
import zipfile


REPOSITORY = Path(__file__).resolve().parents[3]


class BilibiliPackageTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.temporary = tempfile.TemporaryDirectory(prefix="vilox-bilibili-check-")
        cls.addClassCleanup(cls.temporary.cleanup)
        cls.directory = Path(cls.temporary.name)
        cls.archive = cls.directory / "bilibili.vilox-plugin"
        built = subprocess.run(
            [sys.executable, str(REPOSITORY / "extensions/bilibili/build.py"),
             "--output", str(cls.archive)], check=True, text=True,
            capture_output=True,
        )
        cls.package = json.loads(built.stdout)
        cls.cli = cls.directory / "vilox"
        subprocess.run(
            ["go", "build", "-o", str(cls.cli), "./cmd/vilox"],
            cwd=REPOSITORY / "engine", check=True, capture_output=True, text=True,
        )

    def setUp(self):
        self.state = Path(tempfile.mkdtemp(dir=self.directory, prefix="state-"))
        result = self.command("plugin", "install", "--source", str(self.archive))
        self.assertEqual(result["id"], "vilox-bilibili")
        self.assertEqual(result["version"], "1.3.1")

    def command(self, *arguments, payload=None, succeeds=True):
        completed = subprocess.run(
            [str(self.cli), "--state", str(self.state), *arguments],
            input=json.dumps(payload) if payload is not None else "",
            capture_output=True, text=True, timeout=30,
        )
        if not succeeds:
            self.assertNotEqual(completed.returncode, 0, completed.stdout)
            return completed
        self.assertEqual(completed.returncode, 0, completed.stderr)
        return json.loads(completed.stdout)

    def business(self, *arguments, payload):
        params = {
            "pluginId": "vilox-bilibili",
            "action": self.action_ids[" ".join(arguments)],
            "input": payload,
        }
        result = self.command("plugin", "call", "--json", json.dumps(params))
        return result

    action_ids = {
        "hassan fetch": "hassan-fetch",
        "hassan rules": "hassan-rules",
        "hassan import": "hassan-import",
        "ad correlate": "ad-correlate",
        "image preview": "image-preview",
        "mock error": "mock-error",
        "headers decode": "headers-decode",
        "grpc encode": "grpc-encode",
        "grpc decode": "grpc-decode",
        "schema compile": "schema-compile",
        "method resolve": "method-resolve",
        "export grpcurl": "export-grpcurl",
        "moss rewrite": "moss-rewrite",
        "moss decode": "moss-decode",
        "neuron query": "neuron-query",
        "flow decode": "flow-decode",
        "environment plan": "environment-plan",
    }

    def business_call(self, *arguments, payload, succeeds=True):
        params = {
            "pluginId": "vilox-bilibili",
            "action": self.action_ids[" ".join(arguments)],
            "input": payload,
        }
        return self.command("plugin", "call", "--json", json.dumps(params), succeeds=succeeds)

    def test_installed_remote_reads_scene_import_and_correlation(self):
        class Peer(http.server.BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def do_GET(self):
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b"192.0.2.10 fixture.invalid\n")

            def do_POST(self):
                request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                if self.path != "/ruler/rule-open/query" or request["env"] != "uat":
                    self.send_error(400)
                    return
                self.send_response(200)
                self.end_headers()
                self.wfile.write(json.dumps({"code": 0, "data": {"total": 1, "rules": [{
                    "id": 1, "status": 0, "path": "/feed", "request": {"host": "fixture.invalid"},
                    "response": {"code": 200, "body": "{\"id\":9223372036854775807}", "header": {"content-type": "application/json"}},
                }]}}).encode())

        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Peer)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            config = {"baseUrl": f"http://127.0.0.1:{server.server_port}", "environment": "uat"}
            plan = self.business("hassan", "fetch", payload={**config, "color": "fixture"})
            self.assertEqual(plan["hosts"]["fixture.invalid"], "192.0.2.10")
            self.assertEqual(plan["requestHeaders"]["x1-bilispy-color"], "fixture")
            self.assertEqual(plan["networkEnvironment"]["requestHeaderOverrides"]["x1-bilispy-color"], ["fixture"])
            remote = self.business("hassan", "rules", payload=config)
            imported = self.business("hassan", "import", payload={"rules": remote["rules"]})
            self.assertEqual(imported["status"], "decoded")
            self.assertIn("9223372036854775807", imported["scenes"][0]["rules"][0]["body"])
        finally:
            server.shutdown()
            server.server_close()
            thread.join()
        correlated = self.business("ad", "correlate", payload={
            "body": {"id": 9223372036854775807, "ad_info": {"ad_cb": "old", "request_id": "old"}},
            "targets": [{"adCB": "/ad_info/ad_cb", "requestId": "/ad_info/request_id", "prefix": "fixture-"}],
        })
        self.assertEqual(correlated["body"]["id"], 9223372036854775807)
        self.assertEqual(correlated["body"]["ad_info"]["request_id"], "fixture-" + correlated["correlationId"])
        preview = self.business("image", "preview", payload={"bodyBase64": base64.b64encode((Path(__file__).parent / "fixtures/preview.avif").read_bytes()).decode()})
        self.assertIn(b"data:image/avif;base64,", base64.b64decode(preview["files"][0]["bodyBase64"]))

    def test_archive_and_real_cli_lifecycle(self):
        self.assertEqual(self.package["kind"], "cli")
        with zipfile.ZipFile(self.archive) as archive:
            self.assertEqual(set(archive.namelist()),
                             {"README.md", "vilox-plugin.json", "package.json", "vilox-bilibili",
                              "flow.schema.json", "flow.ts", "context.schema.json", "business.ts", "examples/flow-request.json",
                              "examples/flow-response.json"})
            manifest = json.loads(archive.read("vilox-plugin.json"))
            self.assertEqual(manifest["command"], "bilibili")
            actions = {action["id"]: action["command"] for action in manifest["actions"]}
            self.assertEqual(actions["goblin"], "goblin")
            self.assertEqual(manifest["settingsPath"], "~/.vilox/bilibili/config.json")
            self.assertEqual([setting["key"] for setting in manifest["settings"]],
                             ["fawkesToken", "fawkesUser", "zhiliaoKey"])
            self.assertNotIn("deviceBridges", manifest)
        help_result = subprocess.run(
            [str(self.cli), "--state", str(self.state), "help", "plugin", "call"],
            check=True, capture_output=True, text=True,
        )
        self.assertIn("plugin call", help_result.stdout)
        self.command("plugin", "enable", "--id", "vilox-bilibili",
                     "--enabled", "false")
        blocked = self.business_call("mock", "error",
                                     payload={"code": -509}, succeeds=False)
        self.assertEqual(blocked.stdout, "")
        self.command("plugin", "enable", "--id", "vilox-bilibili",
                     "--enabled", "true")
        self.assertEqual(self.business("mock", "error", payload={"code": -509})
                         ["trailers"]["grpc-status"], ["8"])
        self.command("plugin", "remove", "--id", "vilox-bilibili")
        self.assertEqual(self.command("plugin", "list"), [])
        self.assertFalse((self.state / "vilox.sqlite").exists())

    def test_installed_hassan_header_filter_keeps_scope_and_mixed_diagnostics(self):
        source = {"id": 2, "scene_type": 2, "status": 0, "path": "reg:/feed/.*",
                  "request": {"host": "one.invalid|two.invalid", "method": "POST"},
                  "modify": {"header": {"x1-bilispy-color": "filter"}}}
        result = self.business("hassan", "import", payload={"rules": [source]})
        self.assertEqual(result["status"], "decoded")
        scene = result["scenes"][0]
        self.assertEqual(scene["sourceRecord"], source)
        self.assertEqual(len(scene["rules"]), 2)
        for rule in scene["rules"]:
            self.assertEqual(rule["action"], "requestHeaders")
            self.assertEqual(rule["pathRegex"], "^(?:/feed/.*)")
            self.assertEqual(rule["requestHeaderOverrides"], {"x1-bilispy-color": ["filter"]})
            self.assertNotIn("requestHeaders", rule)
            self.assertNotIn("status", rule)
        mixed = self.business("hassan", "import", payload={
            "rules": [{**source, "response": {"code": 200, "body": "do not discard"}}],
        })
        self.assertEqual(mixed["status"], "partial")
        self.assertEqual(mixed["scenes"][0]["rules"], [])
        self.assertEqual(mixed["scenes"][0]["error"]["code"], "IMPORT_REVIEW_REQUIRED")

    def test_error_response_and_metadata_through_installed_binary(self):
        for code, status in [(-509, 8), (-503, 14), (-400, 2)]:
            with self.subTest(code=code):
                response = self.business("mock", "error", payload={"code": code})
                self.assertEqual(response["status"], 200)
                self.assertTrue(response["grpcTrailersOnly"])
                self.assertEqual(response["headers"]["bili-status-code"], [str(code)])
                self.assertEqual(response["trailers"]["grpc-status"], [str(status)])
                # Simulate HTTP/1 terminal metadata folded into headers.
                decoded = self.business("headers", "decode", payload={
                    "headers": {**response["headers"], **response["trailers"]}
                })
                rich = decoded["grpc-status-details-bin"][0]
                self.assertEqual(rich["code"], status)
                self.assertEqual(rich["details"][0]["code"], code)
        decoded = self.business("headers", "decode", payload={
            "headers": {"X-Bili-Fawkes-Req-Bin": ["EgN1YXQ=, EgN1YXQ"]}
        })
        self.assertEqual(decoded["x-bili-fawkes-req-bin"],
                         [{"env": "uat"}, {"env": "uat"}])

    def test_codec_descriptor_import_and_moss_rewrite(self):
        for encoding in ["identity", "gzip", "deflate", "zstd"]:
            with self.subTest(encoding=encoding):
                encoded = self.business("grpc", "encode", payload={
                    "messageType": "bilibili.metadata.fawkes.FawkesReq",
                    "framed": True, "encoding": encoding, "message": {"env": "uat"}
                })
                decoded = self.business("grpc", "decode", payload={
                    "messageType": encoded["messageType"], "framed": True,
                    "bodyBase64": encoded["bodyBase64"], "encoding": encoding,
                })
                self.assertEqual(decoded["messages"][0]["message"], {"env": "uat"})
        unsupported = self.business_call("grpc", "encode", payload={
            "messageType": "bilibili.metadata.fawkes.FawkesReq", "framed": True,
            "encoding": "snappy", "message": {},
        }, succeeds=False)
        self.assertNotEqual(unsupported.returncode, 0)
        compiled = self.business("schema", "compile", payload={
            "sources": {"sample.proto": 'syntax="proto3"; package demo; '
                        'message Req { string label=1; } message Resp {} '
                        'service API { rpc Call(Req) returns (Resp); }'},
            "roots": ["sample.proto"],
        })
        descriptor = self.state / "sample.desc"
        descriptor.write_bytes(base64.b64decode(compiled["descriptorBase64"]))
        resolved = self.business("method", "resolve",
                                 payload={"path": "/demo.API/Call", "direction": "request",
                                          "descriptorBase64": compiled["descriptorBase64"]})
        self.assertEqual(resolved["messageType"], "demo.Req")
        custom = self.business("grpc", "encode", payload={
            "path": "/demo.API/Call", "direction": "request", "framed": True,
            "encoding": "zstd", "message": {"label": "custom descriptor"},
            "descriptorBase64": compiled["descriptorBase64"],
        })
        exported = self.business("export", "grpcurl", payload={
            "flow": {"method": "POST", "url": "https://fixture.invalid/demo.API/Call",
                     "requestHeaders": {"grpc-encoding": "zstd"}},
            "bodyBase64": custom["bodyBase64"], **compiled,
        })
        self.assertIn("demo.API/Call", exported["command"])
        attachments = {item["path"]: base64.b64decode(item["bodyBase64"])
                       for item in exported["files"]}
        self.assertEqual(attachments["request.desc"], descriptor.read_bytes())
        self.assertEqual(json.loads(attachments["request.json"]), {"label": "custom descriptor"})
        frame = self.business("grpc", "encode", payload={
            "messageType": "bilibili.broadcast.v1.BroadcastFrame", "framed": False,
            "message": {"options": {"sequence": "7"}, "target_path": "/demo/Watch",
                        "body": {"@type": "example/bilibili.broadcast.v1.TargetPath",
                                 "target_paths": ["old"]}},
        })
        changed = self.business("moss", "rewrite", payload={
            "bodyBase64": frame["bodyBase64"], "replacement": {"target_paths": ["new"]}
        })
        decoded = self.business("moss", "decode", payload=changed)
        self.assertEqual(decoded["options"], {"sequence": "7"})
        self.assertEqual(decoded["targetPath"], "/demo/Watch")
        self.assertEqual(decoded["typeUrl"], "example/bilibili.broadcast.v1.TargetPath")
        self.assertEqual(decoded["decoded"], {"target_paths": ["new"]})

    def test_neuron_query_reports_damage_without_fabricating_completeness(self):
        # Fixed AppEvent wire: sample.click, sn=2^53+1, CLICK, epid=96852.
        wire = bytes.fromhex(
            "0a0c73616d706c652e636c69636b4081808080808080104802"
            "6a0d0a046570696412053936383532"
        )
        self.assertEqual(len(wire), 40)
        frame = b"RDIO\x00\x00\x00\x28\x45" + wire
        result = self.business("neuron", "query", payload={
            "bodyBase64": base64.b64encode(frame + frame[:-1]).decode(),
            "query": {"eventId": "sample.click", "extendedFields": {"epid": "96852"}},
        })
        self.assertEqual(result["count"], 1)
        self.assertFalse(result["complete"])
        self.assertEqual(result["matches"][0]["event"]["sn"], "9007199254740993")
        self.assertEqual(result["issues"][0]["kind"], "truncated_record")

    def test_flow_payload_becomes_structured_details_in_installed_extension(self):
        payload = b'{"uploads":[{"creative_id":"one"},{"creative_id":"two"}]}'
        flow = {
            "flowId": "flow-live-one", "method": "POST", "lifecycle": "closed",
            "url": "https://cm.bilibili.com/cm/api/fees/wise",
            "requestBodyRef": "evidence-request-one",
        }
        result = self.business("flow", "decode", payload={
            "flow": flow,
            "payloads": {"evidence-request-one": base64.b64encode(payload).decode()},
        })
        self.assertEqual(result["flowId"], flow["flowId"])
        self.assertEqual(result["schemaVersion"], 1)
        self.assertEqual(result["status"], "decoded")
        section = result["sections"][0]
        self.assertEqual(section["kind"], "advertising")
        self.assertEqual(section["evidenceIds"], ["evidence-request-one"])
        self.assertEqual(len(section["data"]["reports"]), 2)
        missing = self.business("flow", "decode", payload={"flow": flow, "payloads": {}})
        self.assertEqual(missing["status"], "unsupported")
        self.assertEqual(missing["sections"][0]["error"]["code"], "PAYLOAD_REQUIRED")
        foreign = self.business_call("flow", "decode", payload={
            "flow": flow, "payloads": {"evidence-other-flow": "eA=="},
        }, succeeds=False)
        self.assertNotEqual(foreign.returncode, 0)
        self.assertEqual(foreign.stdout, "")

    def test_environment_plan_roundtrips_cache_without_remote_access(self):
        plan = self.business("environment", "plan", payload={
            "environment": "uat", "hostsText": "192.0.2.1 app.example\n",
            "overrides": {"app.example": "192.0.2.2"}, "color": "blue",
        })
        self.assertEqual(plan["hosts"], {"app.example": "192.0.2.2"})
        self.assertEqual(plan["requestHeaders"], {"x1-bilispy-color": "blue"})
        self.assertEqual(plan["cache"]["hostsText"], "192.0.2.1 app.example\n")
        replayed = self.business("environment", "plan", payload={
            "environment": "uat", "hostsText": plan["cache"]["hostsText"],
        })
        self.assertEqual(replayed["source"], "hostsText")
        self.assertEqual(replayed["hosts"], {"app.example": "192.0.2.1"})
        unsupported = self.business_call("hassan", "fetch", payload={"environment": "uat"}, succeeds=False)
        self.assertNotEqual(unsupported.returncode, 0)


if __name__ == "__main__":
    unittest.main()
