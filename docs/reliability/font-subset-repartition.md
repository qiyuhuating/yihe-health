# Common UI CJK subset repartition

The shipped common subset is rebuilt from the same Adobe Source Han Serif SC variable OTF (release 2.003R), not a replacement typeface. Upstream SHA-256: `24980e3fdbdf7cbef800133c9bc8937cb65533ca50f0bd0565115db496f57220`. The generator retains all previously common codepoints and promotes characters found in frontend source that are already in the declared coverage. It removes promoted characters from the other CSS unicode ranges; those shard binaries remain unchanged. The full CSS coverage and non-overlap are checked before writing. The common file grows from 304,484 to 394,396 bytes, 579 to 741 codepoints, with 2,223 outline/advance checks at weights 250, 600 and 900. Declared coverage remains 32,637 codepoints. The preload URL and CSS URL include the same content digest to invalidate the previous seven-day static cache.

## Reproduction

Use the pinned upstream OTF and FontTools with Brotli support (see `frontend/qa/rebuild-ui-font.py`). Run `python frontend/qa/rebuild-ui-font.py <upstream-otf>` for validation, or add `--apply` to write the new common font and CSS/preload references. Review and refresh only the intentionally changed integrity baseline entries. Run `python frontend/qa/font-coverage-audit.py`.

Build baseline and candidate separately. With the existing Playwright QA dependencies installed, set CARE_DIST to baseline dist, CARE_NAV_CANDIDATE_DIST to candidate dist, and CARE_NAV_AB_ROUNDS=5, then run `node frontend/qa/navigation-resource-ab.cjs`. The harness switches between the two production bundles using one origin and fixture API responses. It disables HTTP caching through routing; browser process and OS caches persist. `python frontend/qa/font-screenshot-compare.py` (Pillow) compares settled A/B and A/A2 screenshots for three routes at 1440x900 and 390x900. A/A2 and A/B must be pixel-identical for this deterministic fixture. Reports and screenshots are emitted under frontend/qa/artifacts.

## Final measured results

Windows, AMD Ryzen AI 9 H 365, headless Chromium, baseline 9a7d9bd. Five ABBA rounds, ten cold-document samples per variant per page. Font resource counts and transfer sizes were identical across all ten samples within each arm.

| Route | Font requests A/B | Font transfer bytes A/B | Content P50 ms A/B | Font ready P50 ms A/B |
| --- | --- | --- | --- | --- |
| Overview | 16 / 2 | 6,020,288 / 824,096 | 173.9 / 136.2 | 195.5 / 152.8 |
| Devices | 4 / 3 | 1,514,516 / 1,171,084 | 138.8 / 135.9 | 156.9 / 153.9 |
| Notices | 3 / 2 | 1,167,528 / 824,096 | 119.3 / 111.6 | 135.9 / 127.8 |

The content and font-ready timings are browser proxies, not native compositor presentation or real Go/MySQL latency. The small-sample P95 is effectively the sample maximum. The targeted ABBA run completed with no page errors or missing static assets. All six screenshot pairs had zero changed pixels and zero RMSE; all six A/A2 controls also had zero changed pixels. Warm-click samples are baseline-only, not evidence of candidate warm-navigation improvement.

The full browser acceptance script was also attempted against both baseline and candidate. Both timed out at the existing family portal logout button locator at browser-acceptance.cjs:75 (30 seconds); the full suite is therefore not certified. This change does not alter the logout flow. Native WebView2, real database requests, and cold process launch remain outside the measurement scope.
