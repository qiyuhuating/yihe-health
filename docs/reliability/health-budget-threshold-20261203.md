# Health group budget threshold evaluation

Baseline: main `7fdfc8a`. The admission controller formerly sorted two predicted hold-cost arrays and two commit-cost arrays under its mutex to evaluate nearest-rank P75 thresholds. The new implementation counts violations for the two independent thresholds in a single pass per window, stopping when either count exceeds floor(n/4). This is mathematically equivalent to the previous nearest-rank test for the observed, bounded timing domain. No transaction policy, lock budget, cooldown, measurement lifetime, admission limit, or durability setting changes.

## Evidence

Windows amd64, AMD Ryzen AI 9 H 365, Go 1.27.4, GOMAXPROCS=2, identical benchmark fixture, A/B/B/A order, three 250 ms samples per arm.

| Arm | ns/op |
|---|---|
| A1 | 366.7, 367.7, 367.3 |
| B1 | 62.08, 62.18, 62.66 |
| B2 | 67.41, 72.48, 72.14 |
| A2 | 399.8, 410.6, 435.7 |

Pooled medians: 383.75 -> 65.035 ns/op (5.90x; 83.05% lower); both zero heap allocations. This measures the local admission budget calculation, not MySQL COMMIT or SOS end-to-end latency.

The differential test exercises 25,600 deterministic combinations of window populations, ring wraparound, cost estimates, thresholds and preflight states against a sorting-based reference. Existing budget, queue completion, FIFO start, cancellation and priority admission unit tests passed. Four actual isolated MySQL 8.4.13 integration tests passed: signed grouped HTTP and lost COMMIT acknowledgement recovery; SOS priority during ordinary pool checkout; reserved SOS pool under business saturation; unrelated resident emergency isolation. The signed-group integration fixture uses the non-adaptive mode; equivalence of adaptive threshold decisions is established by unit tests, not a mixed-load adaptive performance experiment.

Reproduce from backend:
```sh
go test ./internal/handlers -run '^TestHealthGroupBudget' -bench '^BenchmarkHealthGroupBudgetFits$' -benchmem -benchtime=250ms -count=3
```

Use the identical benchmark fixture on both source versions. Full remote CI and fixed-arrival mixed-workload COMMIT P99 remain unverified.
