# Web font notices

Latin letters and numerals use unmodified Adobe Source Serif 4 variable WOFF2 (Roman and Italic):
https://github.com/adobe-fonts/source-serif
License: source-serif-LICENSE.md

Chinese uses web subsets derived from the official Adobe Source Han Serif SC variable font:
https://github.com/adobe-fonts/source-han-serif
License: source-han-serif-LICENSE.txt

The Chinese web subsets are identified internally as Care Han Serif SC to distinguish these modified web files from the original font, whose reserved font name is Source. This is a subset-distribution alias, not a replacement typeface design. Glyph outlines and weight variations are retained. Latin characters are supplied by Source Serif 4. Adobe authorship, copyright and OFL metadata are retained.

Subset distribution: two WOFF2 tiers with non-overlapping CSS unicode ranges.

| File | Coverage | Size |
| --- | --- | --- |
| `ui-core.woff2` | every CJK/fullwidth character used by the interface copy, plus CJK punctuation | ~368 KB |
| `hanzi-common.woff2` | GB2312 level-1 hanzi (3755) not already in `ui-core` | ~1.85 MB |

`ui-core` covers the static interface, so most pages download only that tier.
`hanzi-common` covers roughly 99.7% of modern Chinese usage and is fetched only
when a page renders a character outside `ui-core` — in practice, dynamic data such
as resident names, notices and addresses. Characters outside both tiers fall back
to the system serif (`Songti SC`, `SimSun`). Generated manifest:
`source-han-serif-sc/subset-manifest.json`, which records per-tier coverage and
the exact CSS unicode ranges.

OFL subsetting and reserved names guidance: https://openfontlicense.org/ofl-faq/#2-6-is-subsetting-a-webfont-considered-modification
