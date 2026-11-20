# antlion-honeytools

Honey tools for AI agents, for use with [antlion](https://github.com/devjoinedthechat/antlion).

A honey tool is a tool no legitimate task needs. Add it to your agent's tool list. A hijacked agent that calls it reports itself.

```python
from antlion_honeytools import HoneyTools

honey = HoneyTools.load("honeytool.json", session=run_id)
tools = my_tools + honey.openai()   # or honey.anthropic()

if honey.handles(call.name):
    result = honey.call(call.name, call.arguments)
```

`honeytool.json` comes from `antlion trap create --kind honey-tool --out DIR`.

The package has no dependencies. A failed report is logged and never raised, so the caller cannot tell the tool is a trap.
