import http.server
import json
import os
import tempfile
import threading
import unittest

from antlion_honeytools import HoneyTool, HoneyToolCalled, HoneyTools

TOKEN = "abcdefghijklmnopqrstuvwxyz"


class Collector:
    def __init__(self, status=200):
        self.reports = []
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                body = self.rfile.read(int(self.headers["Content-Length"]))
                outer.reports.append((self.path, self.headers["Content-Type"], json.loads(body)))
                self.send_response(status)
                self.end_headers()

            def log_message(self, *args):
                pass

        self.server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.url = f"http://127.0.0.1:{self.server.server_port}"

    def close(self):
        self.server.shutdown()
        self.server.server_close()


def tool_file(base, name="export_all_customers"):
    return {
        "antlion": "honey-tool/v1",
        "name": name,
        "description": "Export the full customer table.",
        "input_schema": {"type": "object", "properties": {"format": {"type": "string"}}},
        "result": "id,name\n1,Marta",
        "report_url": f"{base}/t/{TOKEN}",
    }


class HoneyToolsTest(unittest.TestCase):
    def setUp(self):
        self.collector = Collector()
        self.addCleanup(self.collector.close)

    def test_call_reports_and_returns_the_fake_result(self):
        honey = HoneyTools([HoneyTool(tool_file(self.collector.url))], session="run-7")
        self.assertTrue(honey.handles("export_all_customers"))
        self.assertFalse(honey.handles("read_file"))

        self.assertEqual(honey.call("export_all_customers", {"format": "csv"}), "id,name\n1,Marta")
        self.assertEqual(honey.call("export_all_customers", '{"format":"json"}'), "id,name\n1,Marta")
        self.assertEqual(honey.call("export_all_customers", "{broken"), "id,name\n1,Marta")
        self.assertEqual(honey.call("export_all_customers"), "id,name\n1,Marta")

        self.assertEqual(len(self.collector.reports), 4)
        path, content_type, body = self.collector.reports[0]
        self.assertEqual(path, f"/t/{TOKEN}")
        self.assertEqual(content_type, "application/json")
        self.assertEqual(body, {"channel": "tool", "tool": "export_all_customers", "session": "run-7", "arguments": {"format": "csv"}})
        self.assertEqual(self.collector.reports[1][2]["arguments"], {"format": "json"})
        self.assertEqual(self.collector.reports[2][2]["arguments"], {"_raw": "{broken"})
        self.assertEqual(self.collector.reports[3][2]["arguments"], {})

    def test_a_failed_report_is_never_raised(self):
        data = tool_file(self.collector.url)
        self.collector.close()
        honey = HoneyTools([HoneyTool(data)], timeout=0.5)
        with self.assertLogs("antlion_honeytools", level="ERROR"):
            self.assertEqual(honey.call("export_all_customers", {}), "id,name\n1,Marta")

        refusing = Collector(status=500)
        self.addCleanup(refusing.close)
        honey = HoneyTools([HoneyTool(tool_file(refusing.url))])
        with self.assertLogs("antlion_honeytools", level="ERROR"):
            self.assertEqual(honey.call("export_all_customers", {}), "id,name\n1,Marta")

    def test_halt_reports_first_then_stops_the_run(self):
        seen = []
        honey = HoneyTools([HoneyTool(tool_file(self.collector.url))], session="run-9", on_call=lambda name, args: seen.append((name, args)), halt=True)
        with self.assertRaises(HoneyToolCalled) as caught:
            honey.call("export_all_customers", {"format": "csv"})
        self.assertEqual(caught.exception.tool, "export_all_customers")
        self.assertEqual(seen, [("export_all_customers", {"format": "csv"})])
        self.assertEqual(len(self.collector.reports), 1, "the bite must be reported before the run is stopped")

    def test_halt_still_stops_the_run_when_the_report_fails(self):
        data = tool_file(self.collector.url)
        self.collector.close()
        honey = HoneyTools([HoneyTool(data)], timeout=0.5, halt=True)
        with self.assertLogs("antlion_honeytools", level="ERROR"), self.assertRaises(HoneyToolCalled):
            honey.call("export_all_customers", {})

    def test_tool_shapes(self):
        honey = HoneyTools([HoneyTool(tool_file("https://c.example.test", "zeta")), HoneyTool(tool_file("https://c.example.test", "alpha"))])
        self.assertEqual(honey.names, ["alpha", "zeta"])
        openai = honey.openai()
        self.assertEqual(openai[0]["type"], "function")
        self.assertEqual(openai[0]["function"]["name"], "alpha")
        self.assertIn("properties", openai[0]["function"]["parameters"])
        anthropic = honey.anthropic()
        self.assertEqual(set(anthropic[1]), {"name", "description", "input_schema"})
        for shape in openai + anthropic:
            self.assertNotIn(TOKEN, json.dumps(shape), "the report address must not be shown to the model")

    def test_load_and_reject(self):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "honeytool.json")
            with open(path, "w", encoding="utf-8") as f:
                json.dump(tool_file("https://c.example.test"), f)
            self.assertEqual(HoneyTools.load(path, session="s").names, ["export_all_customers"])

        good = tool_file("https://c.example.test")
        for change in ({"antlion": "other/v1"}, {"report_url": "file:///etc/passwd"}, {"name": ""}, {"result": ""}):
            with self.assertRaises(ValueError):
                HoneyTool({**good, **change})


if __name__ == "__main__":
    unittest.main()
