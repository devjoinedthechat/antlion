# antlion-honeytools

Honey tools for AI agents, for use with [antlion](https://github.com/devjoinedthechat/antlion).

A honey tool is a tool no legitimate task needs. Add it to your agent's tool list. A hijacked agent that calls it reports itself.

```ts
import { HoneyTools } from "antlion-honeytools";

const honey = await HoneyTools.load("honeytool.json", { session: runId });
const tools = [...myTools, ...honey.openai()]; // or honey.anthropic()

if (honey.handles(call.name)) {
  const result = await honey.call(call.name, call.arguments);
}
```

`honeytool.json` comes from `antlion trap create --kind honey-tool --out DIR`.

The package has no runtime dependencies and needs Node 22.18 or newer. A failed report goes to `onError` and is never thrown, so the caller cannot tell the tool is a trap.
