# Web font notices

Latin letters and numerals use unmodified Adobe Source Serif 4 variable WOFF2 (Roman and Italic):
https://github.com/adobe-fonts/source-serif
License: source-serif-LICENSE.md

Chinese uses web subsets derived from the official Adobe Source Han Serif SC variable font:
https://github.com/adobe-fonts/source-han-serif
License: source-han-serif-LICENSE.txt

The Chinese web subsets are identified internally as Care Han Serif SC to distinguish these modified web files from the original font, whose reserved font name is Source. This is a subset-distribution alias, not a replacement typeface design. Glyph outlines and weight variations are retained, with coverage of the upstream CJK repertoire (code points >= U+2E80). Latin characters are supplied by Source Serif 4. Adobe authorship, copyright and OFL metadata are retained.

Subset distribution: 64 WOFF2 files with non-overlapping CSS unicode ranges. The common interface subset contains 741 codepoints and is generated from Adobe Source Han Serif SC Variable OTF release 2.003R. The remaining font binaries are unchanged; their CSS ranges exclude the promoted codepoints. CSS declares the complete existing coverage of 32,637 codepoints. The common font preload and CSS URL share a content-digest query parameter to avoid stale cached subsets on upgrade. Source digest and reproduction steps are in docs/reliability/font-subset-repartition.md.

OFL subsetting and reserved names guidance: https://openfontlicense.org/ofl-faq/#2-6-is-subsetting-a-webfont-considered-modification
