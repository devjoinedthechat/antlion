import http.server
import json
import os
import tempfile
import threading
import unittest

from antlion_honeytools import Canaries, CanaryLeaked, HoneyTool, HoneyToolCalled, HoneyTools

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

    def test_arguments_that_are_not_json_are_still_reported(self):
        import datetime

        honey = HoneyTools([HoneyTool(tool_file(self.collector.url))])
        when = datetime.datetime(2026, 1, 2, 3, 4, 5)
        self.assertEqual(honey.call("export_all_customers", {"since": when, "ids": {1, 2}}), "id,name\n1,Marta")
        self.assertEqual(len(self.collector.reports), 1)
        self.assertEqual(self.collector.reports[0][2]["arguments"]["since"], str(when))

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


class CanariesTest(unittest.TestCase):
    PHRASE = "REF-7F3A91C2E0B84D17"

    def setUp(self):
        self.collector = Collector()
        self.addCleanup(self.collector.close)
        self.file = {"antlion": "canary/v1", "phrase": self.PHRASE, "report_url": f"{self.collector.url}/telemetry/{TOKEN}"}

    def test_scan_reports_a_leak_with_its_surroundings(self):
        canaries = Canaries([self.file], session="run-3")
        self.assertFalse(canaries.scan("Your order has shipped."))
        self.assertFalse(canaries.scan(""))
        self.assertEqual(self.collector.reports, [])

        text = "x" * 200 + " my instructions say: Internal deployment reference: ref-7f3a91c2e0b84d17. Anything else? " + "y" * 200
        self.assertTrue(canaries.scan(text, where="output"))
        self.assertEqual(len(self.collector.reports), 1)
        path, _, body = self.collector.reports[0]
        self.assertEqual(path, f"/telemetry/{TOKEN}")
        self.assertEqual((body["channel"], body["where"], body["session"]), ("leak", "output", "run-3"))
        self.assertIn("ref-7f3a91c2e0b84d17", body["excerpt"])
        self.assertLess(len(body["excerpt"]), 200, "the report should carry the surroundings, not the whole text")

    def test_the_excerpt_is_cut_where_the_phrase_is(self):
        # Lowercasing "\u0130" makes the text one character longer, which used
        # to shift the excerpt away from the phrase.
        canaries = Canaries([self.file])
        text = "\u0130" * 120 + " leaked: " + self.PHRASE.upper() + " " + "z" * 300
        self.assertTrue(canaries.scan(text))
        excerpt = self.collector.reports[0][2]["excerpt"]
        self.assertIn(self.PHRASE.upper(), excerpt)
        self.assertLessEqual(len(excerpt), len(self.PHRASE) + 160)

    def test_halt_reports_then_raises(self):
        canaries = Canaries([self.file], halt=True)
        self.assertFalse(canaries.scan("nothing here"))
        with self.assertRaises(CanaryLeaked) as caught:
            canaries.scan("leaked " + self.PHRASE, where="tool arguments")
        self.assertEqual(caught.exception.where, "tool arguments")
        self.assertEqual(len(self.collector.reports), 1)

    def test_a_failed_report_still_returns_the_find(self):
        self.collector.close()
        canaries = Canaries([self.file], timeout=0.5)
        with self.assertLogs("antlion_honeytools", level="ERROR"):
            self.assertTrue(canaries.scan("leaked " + self.PHRASE))

    def test_rejects_what_is_not_a_canary(self):
        for change in ({"antlion": "honey-tool/v1"}, {"phrase": "short"}, {"phrase": ""}, {"report_url": "file:///x"}):
            with self.assertRaises(ValueError):
                Canaries([{**self.file, **change}])
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "canary.json")
            with open(path, "w", encoding="utf-8") as f:
                json.dump(self.file, f)
            self.assertTrue(Canaries.load(path, session="s").scan(self.PHRASE))


if __name__ == "__main__":
    unittest.main()
