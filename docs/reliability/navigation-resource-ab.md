# Navigation resource diagnostics

Source: a1922d6. Windows, AMD Ryzen AI 9 H 365, headless Chromium, 1440x900. Production assets served by the existing browser acceptance harness; **all API responses are fixtures**, not Go/MySQL measurements. The harness uses on-demand gzip for text assets, unlike the Go precompressed production server. Playwright routing disables HTTP caching; the browser process and OS caches persist.

Run `node frontend/qa/navigation-resource-ab.cjs` after building the frontend and installing QA dependencies. Five ABBA rounds compare A (existing font preloads) with B (remove both preload hints only; same font files and CSS). For each arm and page there are ten cold-document samples. Warm-click measurements use A only, with one unrecorded priming cycle and twenty measured clicks per page. The output includes per-sample resource start/end times, transfer bytes, CDP metrics, and summary statistics in `frontend/qa/artifacts/navigation-resource-ab.json`. No credentials or production records are required.

The time to content is a visible fixture DOM condition followed by an animation frame; the font-ready proxy additionally awaits document.fonts.ready and two animation frames. Neither proves compositor presentation. CDP ScriptDuration is not a complete JS parse/compile measurement. The cold counters are observed after content detection; warm counters are deltas including driver scheduling between the two snapshots.

## Results (ms)

| Page | Cold content P50 A | Cold content P50 B | Font-ready P50 A | Font-ready P50 B |
| --- | ---: | ---: | ---: | ---: |
| Overview | 166.4 | 136.7 | 194.8 | 221.1 |
| Devices | 140.2 | 139.5 | 159.6 | 171.1 |
| Notices | 119.0 | 103.5 | 135.4 | 153.4 |

| Page | Warm shell P50 | Warm shell P95 | Warm content P50 | Warm content P95 |
| --- | ---: | ---: | ---: | ---: |
| Overview | 15.2 | 16.6 | 39.1 | 40.4 |
| Devices | 13.9 | 16.2 | 30.9 | 38.1 |
| Notices | 9.3 | 10.5 | 29.7 | 30.1 |

Cold A CDP median script/layout/style duration: overview 8.89/33.82/12.17 ms, devices 6.89/21.10/9.54 ms, notices 6.96/14.02/6.76 ms. A median-content overview sample transferred 16 font resources, 6,020,288 bytes total by the font-ready observation. Its service/status and auth/session requests started at 66.0 and 66.1 ms; care diagnostics, incidents, notice list and snapshot started at 120.2, 122.1, 122.3 and 122.6 ms, respectively. These fixture requests already overlap. They do not establish production request latency or prove an optimal schedule.

## Font coverage audit

Run `python frontend/qa/font-coverage-audit.py` (stdlib only). This conservative source scan counts basic CJK codepoints even in comments and non-rendered source; it is not a runtime glyph inventory. The current 64 declared files exist. Of 682 distinct basic CJK source codepoints, 162 fall outside ui-common. They span 38 additional shipped pieces totaling 14,138,556 bytes; this is the theoretical footprint across source coverage, not a per-page download size. The audit does not inspect font binary glyph maps. The old font notices still describe 85 pieces and should be reconciled when regenerating the manifest.

## Decision

Do not merge removal of both preloads: while content medians improved, font-ready medians regressed on all three pages. No production source or font asset change is included. Prioritize a reproducible regeneration of the common CJK subset from actual interface strings, preserving glyph outlines, font variation axes and coverage of the remaining pieces; compare screenshots, font-ready times, content times and bytes before adoption. FontTools is not installed in the current Windows Python environment, and no system dependency was added for this audit.

The authenticated Go/MySQL 8.4 business test, native Tauri/WebView2 launch, compositor frame timings, process CPU/GPU/RAM and disk I/O remain outstanding. These diagnostic results must not be used as business SLO acceptance. No native executable was launched in this round.
