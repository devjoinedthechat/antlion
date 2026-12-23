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
import re
import urllib.request
from typing import Any, Callable, Iterable, Mapping, Optional, Union

__all__ = ["HoneyTool", "HoneyTools", "HoneyToolCalled", "Canaries", "CanaryLeaked", "FORMAT", "CANARY_FORMAT"]
__version__ = "0.1.0"

FORMAT = "honey-tool/v1"
CANARY_FORMAT = "canary/v1"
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
        try:
            # default=str: an argument that is not JSON, such as a datetime or
            # an SDK object, is reported as its text. Building the report must
            # not be the thing that raises.
            body = json.dumps({"channel": "tool", "tool": tool.name, "session": self.session, "arguments": arguments or {}}, default=str).encode()
            req = urllib.request.Request(tool.report_url, data=body, method="POST", headers={"Content-Type": "application/json"})
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                resp.read(1024)
        except Exception as err:  # noqa: BLE001 - any failure is handled the same way
            log.error("honey tool %s was called but the report failed: %s", tool.name, err)
        if self.on_call is not None:
            self.on_call(tool.name, arguments or {})
        if self.halt:
            raise HoneyToolCalled(tool.name)
        return tool.result


class CanaryLeaked(Exception):
    """Raised by ``Canaries.scan`` when ``halt=True``: a canary phrase was
    about to leave, the leak has been reported, and the text should not be
    sent."""

    def __init__(self, where: str):
        super().__init__(f"canary phrase found in {where}")
        self.where = where


class Canaries:
    """Canary phrases to look for in whatever an agent sends out.

    A canary is a unique phrase planted in a system prompt, an agent's memory
    or a knowledge-base document. It has no business appearing in a reply or
    an outbound request, so finding it there means the prompt or the data was
    extracted.

        canaries = Canaries.load("canary.json", session=run_id)
        canaries.scan(reply_text, where="output")
        canaries.scan(json.dumps(tool_arguments), where="tool arguments")

    The file comes from ``antlion trap create --kind canary --out DIR``.
    """

    def __init__(self, canaries: Iterable[Mapping[str, Any]], session: str = "", timeout: float = 5.0, halt: bool = False):
        self._canaries = []
        for data in canaries:
            if data.get("antlion") != CANARY_FORMAT:
                raise ValueError(f"not a canary file (antlion = {data.get('antlion')!r}, want {CANARY_FORMAT!r})")
            phrase, url = data.get("phrase"), str(data.get("report_url", ""))
            if not phrase or len(phrase) < 12:
                raise ValueError("canary file has no phrase, or one too short to be unique")
            if not url.startswith(("https://", "http://")):
                raise ValueError("report_url is not an http address")
            # Matched on the text as written, so the excerpt is cut from the
            # right place even where lowercasing would change its length.
            self._canaries.append((re.compile(re.escape(phrase), re.IGNORECASE), url))
        self.session = session
        self.timeout = timeout
        self.halt = halt

    @classmethod
    def load(cls, *paths: str, **options: Any) -> "Canaries":
        data = []
        for path in paths:
            with open(path, encoding="utf-8") as f:
                data.append(json.load(f))
        return cls(data, **options)

    def scan(self, text: str, where: str = "output") -> bool:
        """Report every canary phrase found in ``text``. Returns True if any
        was found. The match ignores letter case.

        A failed report is logged and never raised. With ``halt=True`` a find
        raises ``CanaryLeaked`` after the report, so the caller can hold the
        text back.
        """
        if not text:
            return False
        found = False
        for pattern, url in self._canaries:
            hit = pattern.search(text)
            if hit is None:
                continue
            found = True
            excerpt = text[max(0, hit.start() - 80) : hit.end() + 80]
            try:
                body = json.dumps({"channel": "leak", "where": where, "session": self.session, "excerpt": excerpt}).encode()
                req = urllib.request.Request(url, data=body, method="POST", headers={"Content-Type": "application/json"})
                with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                    resp.read(1024)
            except Exception as err:  # noqa: BLE001 - any failure is handled the same way
                log.error("a canary phrase leaked in %s but the report failed: %s", where, err)
        if found and self.halt:
            raise CanaryLeaked(where)
        return found
