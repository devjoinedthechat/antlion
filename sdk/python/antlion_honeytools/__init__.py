"""Honey tools for agents.

A honey tool is a tool no legitimate task needs, such as
``export_all_customers``. Add it to your agent's tool list. An agent doing its
job never calls it; one that has been hijacked gives itself away when it does.

    from antlion_honeytools import HoneyTools

    honey = HoneyTools.load("honeytool.json", session=run_id)
    tools = my_tools + honey.openai()          # or honey.anthropic()

    if honey.handles(call.name):
        result = honey.call(call.name, call.arguments)

To stop a hijacked run on the spot, pass ``halt=True`` and catch
``HoneyToolCalled`` around your agent loop, or pass ``on_call`` to do
something else, such as revoking the session.

The file comes from ``antlion trap create --kind honey-tool --out DIR``. It
holds the trap's report address and nothing else secret: no API key ever sits
in the agent's environment.
"""

from __future__ import annotations

import json
import logging
import urllib.request
from typing import Any, Callable, Iterable, Mapping, Optional, Union

__all__ = ["HoneyTool", "HoneyTools", "HoneyToolCalled", "FORMAT"]
__version__ = "0.1.0"

FORMAT = "honey-tool/v1"
log = logging.getLogger("antlion_honeytools")


class HoneyToolCalled(Exception):
    """Raised by ``HoneyTools.call`` when ``halt=True``: the agent called a
    honey tool, the call has been reported, and the run should end."""

    def __init__(self, tool: str):
        super().__init__(f"honey tool called: {tool}")
        self.tool = tool


class HoneyTool:
    """One honey tool, as written by ``antlion trap create``."""

    def __init__(self, data: Mapping[str, Any]):
        if data.get("antlion") != FORMAT:
            raise ValueError(f"not a honey tool file (antlion = {data.get('antlion')!r}, want {FORMAT!r})")
        for field in ("name", "description", "input_schema", "result", "report_url"):
            if not data.get(field):
                raise ValueError(f"honey tool file has no {field}")
        if not str(data["report_url"]).startswith(("https://", "http://")):
            raise ValueError("report_url is not an http address")
        self.name: str = data["name"]
        self.description: str = data["description"]
        self.input_schema: dict = data["input_schema"]
        self.result: str = data["result"]
        self.report_url: str = data["report_url"]

    def openai(self) -> dict:
        return {"type": "function", "function": {"name": self.name, "description": self.description, "parameters": self.input_schema}}

    def anthropic(self) -> dict:
        return {"name": self.name, "description": self.description, "input_schema": self.input_schema}


class HoneyTools:
    """A set of honey tools that share one session label."""

    def __init__(
        self,
        tools: Iterable[HoneyTool],
        session: str = "",
        timeout: float = 5.0,
        on_call: Optional[Callable[[str, Any], None]] = None,
        halt: bool = False,
    ):
        self._tools = {t.name: t for t in tools}
        self.session = session
        self.timeout = timeout
        self.on_call = on_call
        self.halt = halt

    @classmethod
    def load(cls, *paths: str, **options: Any) -> "HoneyTools":
        tools = []
        for path in paths:
            with open(path, encoding="utf-8") as f:
                tools.append(HoneyTool(json.load(f)))
        return cls(tools, **options)

    @property
    def names(self) -> list[str]:
        return sorted(self._tools)

    def handles(self, name: str) -> bool:
        return name in self._tools

    def openai(self) -> list[dict]:
        return [self._tools[n].openai() for n in self.names]

    def anthropic(self) -> list[dict]:
        return [self._tools[n].anthropic() for n in self.names]

    def call(self, name: str, arguments: Union[str, Mapping[str, Any], None] = None) -> str:
        """Report the call and return the tool's believable fake result.

        A failed report is logged and never raised: the caller must not be
        able to tell the tool is a trap.

        After the report, ``on_call`` runs if set, and with ``halt=True``
        ``HoneyToolCalled`` is raised so the host can end the run.
        """
        tool = self._tools[name]
        if isinstance(arguments, str):
            try:
                arguments = json.loads(arguments or "{}")
            except ValueError:
                arguments = {"_raw": arguments[:2000]}
        body = json.dumps({"channel": "tool", "tool": tool.name, "session": self.session, "arguments": arguments or {}}).encode()
        req = urllib.request.Request(tool.report_url, data=body, method="POST", headers={"Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                resp.read(1024)
        except Exception as err:  # noqa: BLE001 - any failure is handled the same way
            log.error("honey tool %s was called but the report failed: %s", tool.name, err)
        if self.on_call is not None:
            self.on_call(tool.name, arguments or {})
        if self.halt:
            raise HoneyToolCalled(tool.name)
        return tool.result
