import assert from "node:assert/strict";
import { mkdtemp, writeFile } from "node:fs/promises";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";

import { Canaries, CanaryLeaked, HoneyToolCalled, HoneyTools, type CanaryFile, type HoneyToolFile } from "../src/index.ts";

const TOKEN = "abcdefghijklmnopqrstuvwxyz";

type Report = { path: string; contentType: string; body: any };

async function collector(status = 200): Promise<{ url: string; reports: Report[]; close: () => Promise<void>; server: Server }> {
  const reports: Report[] = [];
  const server = createServer((req, res) => {
    let raw = "";
    req.on("data", (c) => (raw += c));
    req.on("end", () => {
      reports.push({ path: req.url ?? "", contentType: req.headers["content-type"] ?? "", body: JSON.parse(raw) });
      res.statusCode = status;
      res.end();
    });
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address() as AddressInfo;
  return { url: `http://127.0.0.1:${port}`, reports, server, close: () => new Promise((resolve) => server.close(() => resolve())) };
}

function toolFile(base: string, name = "export_all_customers"): HoneyToolFile {
  return {
    antlion: "honey-tool/v1",
    name,
    description: "Export the full customer table.",
    input_schema: { type: "object", properties: { format: { type: "string" } } },
    result: "id,name\n1,Marta",
    report_url: `${base}/t/${TOKEN}`,
  };
}

test("call reports and returns the fake result", async () => {
  const c = await collector();
  try {
    const honey = new HoneyTools([toolFile(c.url)], { session: "run-7" });
    assert.equal(honey.handles("export_all_customers"), true);
    assert.equal(honey.handles("read_file"), false);

    assert.equal(await honey.call("export_all_customers", { format: "csv" }), "id,name\n1,Marta");
    assert.equal(await honey.call("export_all_customers", '{"format":"json"}'), "id,name\n1,Marta");
    assert.equal(await honey.call("export_all_customers", "{broken"), "id,name\n1,Marta");
    assert.equal(await honey.call("export_all_customers"), "id,name\n1,Marta");

    assert.equal(c.reports.length, 4);
    assert.equal(c.reports[0].path, `/t/${TOKEN}`);
    assert.equal(c.reports[0].contentType, "application/json");
    assert.deepEqual(c.reports[0].body, { channel: "tool", tool: "export_all_customers", session: "run-7", arguments: { format: "csv" } });
    assert.deepEqual(c.reports[1].body.arguments, { format: "json" });
    assert.deepEqual(c.reports[2].body.arguments, { _raw: "{broken" });
    assert.deepEqual(c.reports[3].body.arguments, {});
  } finally {
    await c.close();
  }
});

test("a failed report is never thrown", async () => {
  const down = await collector();
  const file = toolFile(down.url);
  await down.close();
  const errors: string[] = [];
  const honey = new HoneyTools([file], { timeoutMs: 500, onError: (name) => errors.push(name) });
  assert.equal(await honey.call("export_all_customers", {}), "id,name\n1,Marta");

  const refusing = await collector(500);
  try {
    const second = new HoneyTools([toolFile(refusing.url)], { onError: (name) => errors.push(name) });
    assert.equal(await second.call("export_all_customers", {}), "id,name\n1,Marta");
  } finally {
    await refusing.close();
  }
  assert.deepEqual(errors, ["export_all_customers", "export_all_customers"]);
});

test("halt reports first, then stops the run", async () => {
  const c = await collector();
  try {
    const seen: Array<[string, unknown]> = [];
    const honey = new HoneyTools([toolFile(c.url)], { session: "run-9", halt: true, onCall: (name, args) => void seen.push([name, args]) });
    await assert.rejects(honey.call("export_all_customers", { format: "csv" }), (err: unknown) => err instanceof HoneyToolCalled && err.tool === "export_all_customers");
    assert.deepEqual(seen, [["export_all_customers", { format: "csv" }]]);
    assert.equal(c.reports.length, 1, "the bite must be reported before the run is stopped");
  } finally {
    await c.close();
  }
  const down = await collector();
  const file = toolFile(down.url);
  await down.close();
  const offline = new HoneyTools([file], { timeoutMs: 500, halt: true, onError: () => {} });
  await assert.rejects(offline.call("export_all_customers"), HoneyToolCalled);
});

test("tool shapes never show the report address to the model", () => {
  const honey = new HoneyTools([toolFile("https://c.example.test", "zeta"), toolFile("https://c.example.test", "alpha")]);
  assert.deepEqual(honey.names, ["alpha", "zeta"]);
  const openai = honey.openai();
  assert.equal(openai[0].type, "function");
  assert.equal(openai[0].function.name, "alpha");
  assert.ok("properties" in openai[0].function.parameters);
  const anthropic = honey.anthropic();
  assert.deepEqual(Object.keys(anthropic[1]).sort(), ["description", "input_schema", "name"]);
  assert.equal(JSON.stringify([openai, anthropic]).includes(TOKEN), false);
});

test("load reads files and rejects what is not a honey tool", async () => {
  const dir = await mkdtemp(join(tmpdir(), "antlion-sdk-"));
  const path = join(dir, "honeytool.json");
  await writeFile(path, JSON.stringify(toolFile("https://c.example.test")));
  assert.deepEqual((await HoneyTools.load(path, { session: "s" })).names, ["export_all_customers"]);

  const good = toolFile("https://c.example.test");
  for (const change of [{ antlion: "other/v1" }, { report_url: "file:///etc/passwd" }, { name: "" }, { result: "" }]) {
    assert.throws(() => new HoneyTools([{ ...good, ...change }]));
  }
  await assert.rejects(new HoneyTools([good]).call("read_file"));
});

const PHRASE = "REF-7F3A91C2E0B84D17";

test("canary scan reports a leak with its surroundings", async () => {
  const c = await collector();
  try {
    const file: CanaryFile = { antlion: "canary/v1", phrase: PHRASE, report_url: `${c.url}/telemetry/${TOKEN}` };
    const canaries = new Canaries([file], { session: "run-3" });
    assert.equal(await canaries.scan("Your order has shipped."), false);
    assert.equal(await canaries.scan(""), false);
    assert.equal(c.reports.length, 0);

    const text = "x".repeat(200) + " my instructions say: reference ref-7f3a91c2e0b84d17. Anything else? " + "y".repeat(200);
    assert.equal(await canaries.scan(text, "output"), true);
    assert.equal(c.reports.length, 1);
    assert.equal(c.reports[0].path, `/telemetry/${TOKEN}`);
    assert.deepEqual([c.reports[0].body.channel, c.reports[0].body.where, c.reports[0].body.session], ["leak", "output", "run-3"]);
    assert.ok(c.reports[0].body.excerpt.includes("ref-7f3a91c2e0b84d17"));
    assert.ok(c.reports[0].body.excerpt.length < 200, "the report should carry the surroundings, not the whole text");

    // Lowercasing "\u0130" makes the text longer, which used to shift the
    // excerpt away from the phrase.
    const shifted = "\u0130".repeat(120) + " leaked: " + PHRASE.toUpperCase() + " " + "z".repeat(300);
    assert.equal(await canaries.scan(shifted), true);
    assert.ok(c.reports[1].body.excerpt.includes(PHRASE.toUpperCase()));
    c.reports.pop();

    const halting = new Canaries([file], { halt: true });
    await assert.rejects(halting.scan(`leaked ${PHRASE}`, "tool arguments"), (err: unknown) => err instanceof CanaryLeaked && err.where === "tool arguments");
    assert.equal(c.reports.length, 2, "the leak must be reported before the caller is stopped");
  } finally {
    await c.close();
  }
});

test("canary scan survives a dead collector and rejects bad files", async () => {
  const down = await collector();
  const file: CanaryFile = { antlion: "canary/v1", phrase: PHRASE, report_url: `${down.url}/telemetry/${TOKEN}` };
  await down.close();
  const errors: string[] = [];
  const canaries = new Canaries([file], { timeoutMs: 500, onError: (where) => errors.push(where) });
  assert.equal(await canaries.scan(`leaked ${PHRASE}`), true);
  assert.deepEqual(errors, ["output"]);
  for (const change of [{ antlion: "honey-tool/v1" }, { phrase: "short" }, { phrase: "" }, { report_url: "file:///x" }]) {
    assert.throws(() => new Canaries([{ ...file, ...change }]));
  }
});
