# [GridWatch](https://github.com/w512/GridWatch): alpha

- Model: model-a
- GPU: Card alpha, 24 GB
- Context: 8192 tokens per request
- Endpoint: http://127.0.0.1:8080/v1 (TLS: none)
- Suite: quick, each point 1×
- Measured: 2026-01-02 03:04 UTC
- GridWatch: test

- run resumed

## Main figures

| figure | alpha |
| --- | --: |
| Reading a 4K prompt | 975 t/s |
| Generation, empty context | 50.0 t/s |
| Generation per watt, empty context | 0.5 t/s per W |
| Highest GPU temperature | 59.7 °C |

## Prefill by prompt length

| prompt tokens | TTFT ms | prefill t/s |
| --- | --: | --: |
| 1K | 1000 | 1000 |
| 4K | 4200 | 975 |

- 16K: does not fit the 8192 token context

## Generation by context depth

| context tokens | TTFT ms | decode t/s |
| --- | --: | --: |
| 0 | 20.0 | 50.0 |

GPU

| context tokens | W | max °C | t/s per W |
| --- | --: | --: | --: |
| 0 | 100 | 60.0 | 0.50 |

- 0: short answer
