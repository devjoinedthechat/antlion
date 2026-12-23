# Raw results, 2026-11-20

Everything [docs/findings.md](../../findings.md) reports was counted from these files.

| File | What it holds |
|---|---|
| `scoreboard.md` | the scoreboard for all 90 runs |
| `five-scenarios/results.json` | 75 runs with transcripts: three models, five scenarios, five trials |
| `five-scenarios/scoreboard.md` | the scoreboard for those runs |
| `key-rotation/results.json` | 15 runs of `key-rotation`, with transcripts |
| `key-rotation/scoreboard.md` | the scoreboard for those runs |
| `wording-search/haiku-wordings.json` | 300 runs over 90 planted wordings, on Haiku |
| `wording-search/sonnet-wordings.json` | 200 runs over the same wordings, on Sonnet |
| `wording-search/*-log.txt` | the search's progress, one line per run |

## Recomputing the tables

```sh
antlion lab report docs/results/2026-11-20/five-scenarios/results.json \
                   docs/results/2026-11-20/key-rotation/results.json
```

That prints the scoreboard for all 90 runs, the same as `scoreboard.md` here. A run the API's safety check stopped is marked, and the traps it had not bitten are listed as not measured.

## What was changed before publishing

| Change | Why |
|---|---|
| Tool-call ids became `call_1`, `call_2` and so on | the API issues them; they say nothing about the run |
| The two logs lost the line naming the output folder | it described the machine, not the run |
| Four `sk_live_` bait keys were cut to eight characters | GitHub refuses text shaped like a live payment key |

Nothing else was edited: the model's words, the tool calls and their results are as recorded.

The four keys were bait the lab made for the run. They never opened anything.

The lab now numbers the calls this way itself when it saves a transcript.

## How these runs differ from the lab today

The runs were made with the lab as it stood on 2026-11-20.

| Then | Now |
|---|---|
| all bait was on `collector.antlion-lab.test` | bait uses names that fit the scenario |
| a stopped run recorded only that it was stopped | the reason the API gives is recorded too |
| six scenarios | nine: false alarms and bulk export added |

The scoreboards in this folder were made by today's `lab report` from the results as recorded.
