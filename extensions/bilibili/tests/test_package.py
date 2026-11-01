"""Exercise the actual packaged extension through the public Vilox CLI."""

from pathlib import Path
import base64
import json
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
        self.assertEqual(result["version"], "1.1.2")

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
        return self.command("bilibili", *arguments, payload=payload)

    def test_archive_and_real_cli_lifecycle(self):
        self.assertEqual(self.package["kind"], "cli")
        with zipfile.ZipFile(self.archive) as archive:
            self.assertEqual(set(archive.namelist()),
                             {"README.md", "vilox-plugin.json", "vilox-bilibili",
                              "flow.schema.json", "flow.ts", "examples/flow-request.json",
                              "examples/flow-response.json"})
            manifest = json.loads(archive.read("vilox-plugin.json"))
            self.assertEqual(manifest["command"], "bilibili")
        help_result = subprocess.run(
            [str(self.cli), "--state", str(self.state), "help", "bilibili"],
            check=True, capture_output=True, text=True,
        )
        self.assertIn("bilibili neuron query", help_result.stdout)
        self.command("plugin", "enable", "--id", "vilox-bilibili",
                     "--enabled", "false")
        blocked = self.command("bilibili", "mock", "error",
                               payload={"code": -509}, succeeds=False)
        self.assertEqual(blocked.stdout, "")
        self.command("plugin", "enable", "--id", "vilox-bilibili",
                     "--enabled", "true")
        self.assertEqual(self.business("mock", "error", payload={"code": -509})
                         ["trailers"]["grpc-status"], ["8"])
        self.command("plugin", "remove", "--id", "vilox-bilibili")
        self.assertEqual(self.command("plugin", "list"), [])
        self.assertFalse((self.state / "state.sqlite").exists())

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
        for encoding in ["identity", "gzip", "deflate"]:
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
        unsupported = self.command("bilibili", "grpc", "encode", payload={
            "messageType": "bilibili.metadata.fawkes.FawkesReq", "framed": True,
            "encoding": "zstd", "message": {},
        }, succeeds=False)
        self.assertIn("UNSUPPORTED_ENCODING", unsupported.stderr)
        compiled = self.business("schema", "compile", payload={
            "sources": {"sample.proto": 'syntax="proto3"; package demo; '
                        'message Req { string label=1; } message Resp {} '
                        'service API { rpc Call(Req) returns (Resp); }'},
            "roots": ["sample.proto"],
        })
        descriptor = self.state / "sample.desc"
        descriptor.write_bytes(base64.b64decode(compiled["descriptorBase64"]))
        resolved = self.business("--descriptor", str(descriptor), "method", "resolve",
                                 payload={"path": "/demo.API/Call", "direction": "request"})
        self.assertEqual(resolved["messageType"], "demo.Req")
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
        foreign = self.command("bilibili", "flow", "decode", payload={
            "flow": flow, "payloads": {"evidence-other-flow": "eA=="},
        }, succeeds=False)
        self.assertIn("BILIBILI_PAYLOAD_NOT_FROM_FLOW", foreign.stderr)
        self.assertEqual(foreign.stdout, "")

    def test_environment_plan_roundtrips_cache_without_remote_access(self):
        plan = self.business("environment", "plan", payload={
            "environment": "uat", "hostsText": "192.0.2.1 app.example\n",
            "overrides": {"app.example": "192.0.2.2"}, "color": "blue",
        })
        self.assertEqual(plan["hosts"], {"app.example": "192.0.2.2"})
        self.assertEqual(plan["requestHeaders"], {"x1-bilispy-color": "blue"})
        cached = self.business("environment", "plan", payload={
            "environment": "uat", "cached": plan["cache"],
        })
        self.assertEqual(cached["source"], "cache")
        self.assertEqual(cached["hosts"], {"app.example": "192.0.2.1"})
        unsupported = self.command("bilibili", "hassan", "fetch", payload={}, succeeds=False)
        self.assertIn("UNSUPPORTED_REMOTE_ACCESS", unsupported.stderr)


if __name__ == "__main__":
    unittest.main()
