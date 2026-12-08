# Methodology

All times are taken with a monotonic clock on the client, from the moment the request is sent. Requests use streaming, `temperature: 0`, a fixed `seed` and `stream_options.include_usage`. If a reused connection turns out to be closed before the server answers anything, the request is repeated on a new one; the clock keeps running from the first attempt.

| Number | Definition |
|---|---|
| TTFT | arrival of the first chunk with reasoning, content or tool call text |
| prefill t/s | (prompt tokens − cached tokens) / TTFT; includes network and queueing |
| decode t/s | (completion tokens − 1) / (last chunk − first chunk); tokens come from `usage`, because speculative decoding puts several into one chunk |
| total t/s | parallel test: all completion tokens / (last chunk of any stream − first chunk of any stream) |
| srv prefill, srv decode | llama.cpp's own `timings`, when the server sends them; shown next to the client numbers, never mixed with them |
| gaps, stalls | time between consecutive chunks; a stall is a gap over 250 ms |

Every point is measured `-repeat` times (3 by default) and reported as the median; the JSON keeps every sample, p90, minimum and maximum. In the cache test a repetition is a whole conversation. Each test starts with one unrecorded warmup request.

**Prompt length.** Tokenizers differ, so each run first calibrates characters per token on the server with two requests. The text is generated: varied prose and code, the same body on every machine for a given point and repetition.

**Prompt cache.** Outside the cache test, every prompt starts with a random nonce so that an earlier request cannot be reused. If the server still reports cached tokens, the sample is flagged.

**Conversation cache** (`cache`). One repetition is a conversation of five turns: a prompt of about 20K tokens, then four short questions. Each request carries the whole history, including the server's own answers (their text, not their reasoning), as a chat client would; answers are limited to 64 tokens. Reported per turn: prompt tokens, cached tokens as the server states them (llama.cpp's `cache_n` or `usage.prompt_tokens_details.cached_tokens`; the median counts zeros), TTFT, and TTFT as a share of turn 1. A later turn counts as reused if the cached tokens cover at least half of the previous turn's prompt. Otherwise it is marked: "history was read again", or, if it still took less than half the time of turn 1, "server reports no reuse, but the turn was much faster than the first". No prefill rate is given for later turns, and no decode rate for any turn. The test is skipped if the whole conversation does not fit the context.

**Speculation** (`spec`). Four kinds of output: prose, new code, JSON (512 tokens each) and an edit, where the model prints back a source file of about 270 lines with one string replaced (up to 4096 tokens). Reported per kind: answer t/s (the speed of the answer itself), decode t/s over everything generated, drafted tokens, the share accepted (llama.cpp's `draft_n` and `draft_n_accepted`, summed over repetitions; "–" if the server reports none) and answer speed relative to prose. Repetitions of the first three kinds ask about different subjects, because some speculators remember earlier requests; for the same reason, a server that has run this test before may do better on a second run. An edit answer is marked unless it contains the new string and at least 95% of the file's non-blank lines. These requests ask a reasoning model not to think (`chat_template_kwargs: {"enable_thinking": false}`; dropped if the server rejects the field), because otherwise a short limit is spent on reasoning and every kind measures the same text. If the model reasons anyway, the limit of the first three kinds is raised to 4096 tokens so that the answer is reached. Output that includes reasoning is marked, since it mixes another kind of text into the numbers, and so is a sample in which the answer never began.

Without reasoning, answer t/s equals decode t/s. After reasoning it is (answer tokens − 1) / (last chunk − first content chunk). Servers count reasoning and answer together, so the answer's tokens are an estimate: completion tokens × the share of chunks that carried content. It is exact when every chunk holds one token, is marked as an estimate, and is left out below 32 tokens. Drafted and accepted tokens always cover the whole output. A server without speculative decoding still shows the speed per kind.

**Tool calls** (`tools`). The request has a system prompt of about 10K tokens and 20 function definitions, and a task that needs a call. One repetition is two requests: **cold**, with a fresh system prompt, and **cached**, with the same system prompt and tools and another task. Reported: TTFT, the time until the last piece of the tool call arguments, and how many answers were valid. Valid means at least one call, and every call names an offered function with a JSON object holding all its required arguments. This checks the form of the call, not whether it was the right one. The cached request is judged for reuse as in the cache test.

**Images** (`vision`). The same short question without a picture (the "text" point) and with a generated square PNG of 512, 1024 and 2048 pixels. Every picture differs, so none can come from a cache. Reported: prompt tokens and TTFT, and how much each adds over the text point. A picture that adds fewer than 32 tokens is marked as probably ignored. If the server refuses images, the picture points are skipped.

**Agent session** (`replay`, only in `full`). A generated, not recorded, session of a coding agent: a 5K-token system prompt with the 20 tools, a task, then file contents, search results and test logs as tool results, and one follow-up request; ten requests, ending near 22K tokens of context. The assistant turns in the history are scripted, so every server gets the same requests whatever its model answers; the generated answers are measured and thrown away. A server therefore reads the scripted answer again where a live agent would have it cached. Reported per step: prompt and cached tokens, TTFT, generated tokens and total time, and the sum of the totals. Answers can end before their limit, so compare totals only between runs of the same model.

**Slot eviction** (`slots`, only in `full`). A dialogue with a prompt of about 16K tokens, then 0 to 3 other dialogues of the same size, then a short second turn of the first one. Reported per number of other dialogues: cached tokens and TTFT of that second turn, and TTFT as a share of the first turn ("cold"). The second turn is judged for reuse as in the cache test.

**Contention** (`contention`, only in `full`). A short request (about 1K tokens in, 128 out), alone and while background streams generate: one or two sent with `X-GridCore-Class: batch`, or two with the same `interactive` class as the measured request. Servers other than GridCore ignore the header, so for them the last two points are the same situation. The measured request is sent once every background stream has produced text, or after 15 seconds; in that case the sample says how many were running.

**Idle** (`idle`, only in `full`). A short request to wake the server, then nothing for 1, 6 or 15 minutes, then the measured request (about 1K tokens). Each pause is measured once. The pauses only mean something if nobody else uses the server.

**Sustained load** (`thermal`, only in `full`). Ten minutes of back-to-back requests of 512 tokens. A request belongs to the minute in which it started. Reported per minute: decode t/s and its ratio to the first minute. Temperature and clocks are not recorded yet.

**Resumed runs.** `-resume` keeps the tests that ran to their end, including those skipped on purpose, and measures the others again from their first point, with the saved prompt calibration. It refuses a different URL, model, request class or context size. The report keeps when it was resumed and warns that its tests were measured at different times.

**GPU** (`-gpu local` or `ssh://user@host`). The card is read about four times a second for the whole run: power, temperature, core and memory clocks, load and memory in use. NVIDIA cards are read with `nvidia-smi`, AMD cards on Linux from sysfs (temperature is the "edge" sensor); macOS is not supported yet. With several cards the one with the most memory is taken, or `?gpu=N`. Readings are stamped when they arrive on the client.

Per request, from the readings between sending it and its end: mean power, highest temperature and mean core clock; none if fewer than two readings fall into the request. **t/s per W** is the generation speed (all streams together for parallel requests) divided by the mean power from the first token to the end, so it is the same as tokens per joule. Power is the card's as reported by the driver, not the machine's at the wall. A request during which the NVIDIA driver reports a thermal slowdown is marked; for AMD cards look at the clocks and temperature.

Between tests, if the card is more than 10 °C warmer than at the start of the run, GridWatch waits until it has cooled, at most two minutes.

**Flags.** A point is marked when something could distort it: part of the prompt came from cache, the answer was shorter than asked (after one retry), a parallel stream waited in the queue, or the server sent no usage and token counts are estimates.

**Context window.** Points that do not fit the context reported by llama-server's `/props` (or `-ctx`) are skipped. Without that information they are tried, and skipped if the server refuses the prompt.

**Live rate.** The number on screen during a run counts chunks and is approximate. The terminal UI never sits between the network and the clock.
