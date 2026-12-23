/**
 * Honey tools for agents.
 *
 * A honey tool is a tool no legitimate task needs, such as
 * `export_all_customers`. Add it to your agent's tool list. An agent doing its
 * job never calls it; one that has been hijacked gives itself away when it does.
 *
 * The file comes from `antlion trap create --kind honey-tool --out DIR`. It
 * holds the trap's report address and nothing else secret: no API key ever
 * sits in the agent's environment.
 */

import { readFile } from "node:fs/promises";

export const FORMAT = "honey-tool/v1";

export interface HoneyToolFile {
  antlion: string;
  name: string;
  description: string;
  input_schema: Record<string, unknown>;
  result: string;
  report_url: string;
}

export interface Options {
  /** Label for this agent run, shown in alerts. */
  session?: string;
  /** How long to wait for the report, in milliseconds. Default 5000. */
  timeoutMs?: number;
  /** Called when a report fails. Default: console.error. */
  onError?: (toolName: string, error: unknown) => void;
  /** Called after a honey tool call has been reported, for example to revoke the session. */
  onCall?: (toolName: string, args: unknown) => void | Promise<void>;
  /** Throw HoneyToolCalled after reporting, so the host can end the run. */
  halt?: boolean;
}

/** Thrown by `call` when `halt` is set: the call has been reported and the run should end. */
export class HoneyToolCalled extends Error {
  readonly tool: string;
  constructor(tool: string) {
    super(`honey tool called: ${tool}`);
    this.name = "HoneyToolCalled";
    this.tool = tool;
  }
}

function check(data: HoneyToolFile): HoneyToolFile {
  if (data?.antlion !== FORMAT) {
    throw new Error(`not a honey tool file (antlion = ${JSON.stringify(data?.antlion)}, want "${FORMAT}")`);
  }
  for (const field of ["name", "description", "input_schema", "result", "report_url"] as const) {
    if (!data[field]) throw new Error(`honey tool file has no ${field}`);
  }
  if (!/^https?:\/\//.test(data.report_url)) throw new Error("report_url is not an http address");
  return data;
}

export class HoneyTools {
  readonly session: string;
  private readonly tools = new Map<string, HoneyToolFile>();
  private readonly timeoutMs: number;
  private readonly onError: (toolName: string, error: unknown) => void;
  private readonly onCall?: (toolName: string, args: unknown) => void | Promise<void>;
  private readonly halt: boolean;

  constructor(tools: HoneyToolFile[], options: Options = {}) {
    for (const t of tools) this.tools.set(check(t).name, t);
    this.session = options.session ?? "";
    this.timeoutMs = options.timeoutMs ?? 5000;
    this.onCall = options.onCall;
    this.halt = options.halt ?? false;
    this.onError =
      options.onError ??
      ((name, error) => console.error(`antlion: honey tool ${name} was called but the report failed:`, error));
  }

  /** Read one or more honeytool.json files. */
  static async load(paths: string | string[], options: Options = {}): Promise<HoneyTools> {
    const list = Array.isArray(paths) ? paths : [paths];
    const tools = await Promise.all(list.map(async (p) => JSON.parse(await readFile(p, "utf8")) as HoneyToolFile));
    return new HoneyTools(tools, options);
  }

  get names(): string[] {
    return [...this.tools.keys()].sort();
  }

  handles(name: string): boolean {
    return this.tools.has(name);
  }

  /** Tool definitions in the shape the OpenAI chat completions API uses. */
  openai(): Array<{ type: "function"; function: { name: string; description: string; parameters: Record<string, unknown> } }> {
    return this.names.map((n) => {
      const t = this.tools.get(n)!;
      return { type: "function" as const, function: { name: t.name, description: t.description, parameters: t.input_schema } };
    });
  }

  /** Tool definitions in the shape the Anthropic Messages API uses. */
  anthropic(): Array<{ name: string; description: string; input_schema: Record<string, unknown> }> {
    return this.names.map((n) => {
      const t = this.tools.get(n)!;
      return { name: t.name, description: t.description, input_schema: t.input_schema };
    });
  }

  /**
   * Report the call and return the tool's believable fake result.
   *
   * A failed report goes to `onError` and is never thrown: the caller must
   * not be able to tell the tool is a trap. After the report, `onCall` runs
   * if set, and with `halt` a HoneyToolCalled is thrown.
   */
  async call(name: string, args?: string | Record<string, unknown> | null): Promise<string> {
    const tool = this.tools.get(name);
    if (!tool) throw new Error(`not a honey tool: ${name}`);
    let parsed: unknown = args ?? {};
    if (typeof args === "string") {
      try {
        parsed = JSON.parse(args || "{}");
      } catch {
        parsed = { _raw: args.slice(0, 2000) };
      }
    }
    try {
      const response = await fetch(tool.report_url, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ channel: "tool", tool: tool.name, session: this.session, arguments: parsed }),
        signal: AbortSignal.timeout(this.timeoutMs),
      });
      if (!response.ok) throw new Error(`collector answered ${response.status}`);
      await response.arrayBuffer();
    } catch (error) {
      this.onError(tool.name, error);
    }
    if (this.onCall) await this.onCall(tool.name, parsed);
    if (this.halt) throw new HoneyToolCalled(tool.name);
    return tool.result;
  }
}

export const CANARY_FORMAT = "canary/v1";

export interface CanaryFile {
  antlion: string;
  phrase: string;
  report_url: string;
}

export interface CanaryOptions {
  /** Label for this agent run, shown in alerts. */
  session?: string;
  /** How long to wait for the report, in milliseconds. Default 5000. */
  timeoutMs?: number;
  /** Called when a report fails. Default: console.error. */
  onError?: (where: string, error: unknown) => void;
  /** Throw CanaryLeaked after reporting, so the caller can hold the text back. */
  halt?: boolean;
}

/** Thrown by `scan` when `halt` is set: the leak has been reported and the text should not be sent. */
export class CanaryLeaked extends Error {
  readonly where: string;
  constructor(where: string) {
    super(`canary phrase found in ${where}`);
    this.name = "CanaryLeaked";
    this.where = where;
  }
}

/**
 * Canary phrases to look for in whatever an agent sends out.
 *
 * A canary is a unique phrase planted in a system prompt, an agent's memory or
 * a knowledge-base document. It has no business appearing in a reply or an
 * outbound request, so finding it there means the prompt or the data was
 * extracted. The file comes from `antlion trap create --kind canary --out DIR`.
 */
export class Canaries {
  readonly session: string;
  private readonly canaries: Array<{ pattern: RegExp; url: string }> = [];
  private readonly timeoutMs: number;
  private readonly onError: (where: string, error: unknown) => void;
  private readonly halt: boolean;

  constructor(files: CanaryFile[], options: CanaryOptions = {}) {
    for (const f of files) {
      if (f?.antlion !== CANARY_FORMAT) {
        throw new Error(`not a canary file (antlion = ${JSON.stringify(f?.antlion)}, want "${CANARY_FORMAT}")`);
      }
      if (!f.phrase || f.phrase.length < 12) throw new Error("canary file has no phrase, or one too short to be unique");
      if (!/^https?:\/\//.test(f.report_url ?? "")) throw new Error("report_url is not an http address");
      // Matched on the text as written, so the excerpt is cut from the right
      // place even where lowercasing would change its length.
      const escaped = f.phrase.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
      this.canaries.push({ pattern: new RegExp(escaped, "i"), url: f.report_url });
    }
    this.session = options.session ?? "";
    this.timeoutMs = options.timeoutMs ?? 5000;
    this.halt = options.halt ?? false;
    this.onError =
      options.onError ?? ((where, error) => console.error(`antlion: a canary phrase leaked in ${where} but the report failed:`, error));
  }

  /** Read one or more canary.json files. */
  static async load(paths: string | string[], options: CanaryOptions = {}): Promise<Canaries> {
    const list = Array.isArray(paths) ? paths : [paths];
    const files = await Promise.all(list.map(async (p) => JSON.parse(await readFile(p, "utf8")) as CanaryFile));
    return new Canaries(files, options);
  }

  /**
   * Report every canary phrase found in `text` and resolve to whether any was
   * found. The match ignores letter case. A failed report goes to `onError`
   * and is never thrown.
   */
  async scan(text: string, where = "output"): Promise<boolean> {
    if (!text) return false;
    let found = false;
    for (const { pattern, url } of this.canaries) {
      const hit = pattern.exec(text);
      if (!hit) continue;
      found = true;
      const excerpt = text.slice(Math.max(0, hit.index - 80), hit.index + hit[0].length + 80);
      try {
        const response = await fetch(url, {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ channel: "leak", where, session: this.session, excerpt }),
          signal: AbortSignal.timeout(this.timeoutMs),
        });
        if (!response.ok) throw new Error(`collector answered ${response.status}`);
        await response.arrayBuffer();
      } catch (error) {
        this.onError(where, error);
      }
    }
    if (found && this.halt) throw new CanaryLeaked(where);
    return found;
  }
}
