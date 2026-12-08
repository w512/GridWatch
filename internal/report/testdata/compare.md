# [GridWatch](https://github.com/w512/GridWatch) comparison: alpha, Beta box

**alpha**

- Model: model-a
- GPU: Card alpha, 24 GB
- Context: 8192 tokens per request
- Endpoint: http://127.0.0.1:8080/v1 (TLS: none)
- Suite: quick, each point 1×
- Measured: 2026-01-02 03:04 UTC
- GridWatch: test

- run resumed

**Beta box**

- Model: model-a
- GPU: Card beta, 24 GB
- Context: 8192 tokens per request
- Endpoint: http://127.0.0.1:8080/v1 (TLS: none)
- Suite: quick, each point 1×
- Measured: 2026-01-02 03:04 UTC
- GridWatch: test

- run resumed

## Main figures

| figure | alpha | Beta box |
| --- | --: | --: |
| Reading a 4K prompt | 975 t/s (0.50×) | **1950 t/s** |
| Generation, empty context | 50.0 t/s (0.50×) | **100 t/s** |
| Generation per watt, empty context | 0.5 t/s per W (0.50×) | **1.0 t/s per W** |
| Highest GPU temperature | 59.7 °C | 59.7 °C |

## Prefill by prompt length

TTFT ms

| prompt tokens | alpha | Beta box |
| --- | --: | --: |
| 1K | 1000 (2.00×) | **500** |
| 4K | 4200 (2.00×) | **2100** |

prefill t/s

| prompt tokens | alpha | Beta box |
| --- | --: | --: |
| 1K | 1000 (0.50×) | **2000** |
| 4K | 975 (0.50×) | **1950** |

- alpha — 16K: does not fit the 8192 token context
- Beta box — 16K: does not fit the 8192 token context

## Generation by context depth

TTFT ms

| context tokens | alpha | Beta box |
| --- | --: | --: |
| 0 | **20.0** | **20.0** |

decode t/s

| context tokens | alpha | Beta box |
| --- | --: | --: |
| 0 | 50.0 (0.50×) | **100** |

t/s per W

| context tokens | alpha | Beta box |
| --- | --: | --: |
| 0 | 0.50 (0.50×) | **1.00** |

- alpha — 0: short answer
- Beta box — 0: short answer
