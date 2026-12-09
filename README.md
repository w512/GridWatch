# GridWatch

**What does your local LLM server actually deliver?**

GridWatch measures any server with an OpenAI-compatible API the way a client sees it: long prompts, a filling context window and several requests at once. It is one static binary with a live terminal UI, a headless mode, and reports in JSON, HTML and Markdown. It is the companion of [GridCore](https://github.com/w512/GridCore), which schedules work on one GPU.

Status: early. `bench` has twelve tests; `gridwatch watch` is not written yet.

## Quickstart

```sh
make build
bin/gridwatch probe -url http://127.0.0.1:8080/v1
bin/gridwatch bench -url http://127.0.0.1:8080/v1
```

No GPU or model at hand: `go run ./scripts/fakeserver` and point `-url` at `http://127.0.0.1:8099/v1`.

## Commands

| | |
|---|---|
| `gridwatch bench` | run a suite (`-suite quick`, `standard`, `full` or a list such as `prefill,cache`), `-repeat`, `-headless`, `-out` |
| `gridwatch probe` | one short request: models, context, usage and timings support |
| `gridwatch report RUN.json` | print a saved run; `-html`, `-md` write its pages again |
| `gridwatch compare A.json B.json …` | up to eight runs side by side in one page; `-out`, `-md`, `NAME=A.json` to name a run |
| `gridwatch pin https://host:port` | certificate fingerprint for `tls_pin` |
| `gridwatch targets` | list the targets in the config |

A run that was interrupted, or in which a test failed, is continued with `gridwatch bench -resume runs/run-….json`. Finished tests are kept, the others are measured again from their start, and the file is updated in place. The target must be the same and still serve the same model. With `-suite` a run is extended: `-resume RUN.json -suite full` adds to a `standard` run the tests it lacks.

In the terminal UI: `p` pauses before the next request, `s` skips the current test, `q` stops and saves.

## Tests

| Test | What it varies | What it reports |
|---|---|---|
| `prefill` | prompt length, 1K to 128K tokens | time to first token, prompt tokens/s |
| `decode` | context already filled before generating | generation tokens/s |
| `spec` (not in `quick`) | kind of output: prose, code, JSON, reprinting a file with one edit | generation tokens/s, accepted draft tokens |
| `cache` (not in `quick`) | follow-up turns after a 20K-token prompt | cached tokens and time to first token per turn |
| `vision` (not in `quick`) | a picture of 512, 1024 or 2048 px | tokens and time the picture adds |
| `tools` (not in `quick`) | a 10K-token system prompt with 20 tools, cold and cached | time to first token, time until the call is complete, valid calls |
| `concurrency` | requests sent at once | tokens/s in total and per stream, queueing |
| `replay` (`full`) | the steps of a generated coding agent session | time to first token and total time per step |
| `slots` (`full`) | other dialogues between two turns of one | whether it kept its cache |
| `contention` (`full`) | background streams, with GridCore classes | time to first token and speed of a short request |
| `idle` (`full`) | 1, 6 and 15 minutes without requests | time to first token afterwards |
| `thermal` (`full`) | ten minutes of continuous generation | speed minute by minute |

How each number is computed: [docs/methodology.md](docs/methodology.md).

## Reports

`bench` saves `run-….json` and, next to it, the same run as `.html` and `.md`. The HTML is a single file with charts and tables that loads nothing and runs no scripts, so it can be mailed as it is. It shows the endpoint's address and your target's notes; look at it before sending it on.

`compare` ranks figures between runs of the same model, or between all runs when they are different models on one machine, and says what else differs.

## GPU power and temperature

Add `-gpu local`, or `-gpu ssh://user@host` when the server is another machine (or `gpu:` in the target). The report then holds a timeline of the card and, per point, watts, temperature, clock and tokens per second per watt. NVIDIA (`nvidia-smi`), AMD on Linux and Apple silicon (`brew install macmon`) are supported. SSH must log in without a password prompt; GridWatch only reads.

## Targets, keys and TLS

Copy [gridwatch.example.yaml](gridwatch.example.yaml) to `gridwatch.yaml`, then `gridwatch bench -target NAME`.

- API keys are read from environment variables (or an `env_file`); they are never written to reports or error messages.
- A self-signed server is trusted by pinning its certificate (`tls_pin`): any other certificate fails the handshake before anything is sent.
- `-insecure` exists, and the report records that TLS was not verified.
- With GridCore, `-class background` or `batch` sends the matching `X-GridCore-Class`.

## License

MIT
