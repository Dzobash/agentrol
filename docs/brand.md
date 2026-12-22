# agentrol brand guide

How to use the agentrol logo, colours, and type. All files are in
[`docs/assets/brand/`](assets/brand/README.md). The decision is
[ADR 0002](adr/0002-visual-identity.md).

<p align="center">
  <img src="assets/brand/agentrol-logo.svg" alt="agentrol logo" height="80">
</p>

## 1. The idea

The mark shows **one coordinator and the plans it works with**. The ring is the
coordinator that hands out the work. The three blocks are subscriptions. They are all
the same size, because the point of agentrol is to use every plan evenly.

It shares the rounded tile, the 100-unit grid, the 4.5 stroke, and the Space Grotesk
wordmark with its sister projects, and the accent ring with Apptrol and mustertrol. The
colours are its own: plum, next to three blue sisters. The palette follows the spirit of
Sanzō Wada's *A Dictionary of Color Combinations*: one deep tone, one light tone, and one
accent. It is not copied from the book.

## 2. Files

| File | Use it for |
|---|---|
| [`agentrol-logo.svg`](assets/brand/agentrol-logo.svg) | **Primary logo** (mark and wordmark) on light backgrounds |
| [`agentrol-logo-dark.svg`](assets/brand/agentrol-logo-dark.svg) | Primary logo on dark backgrounds |
| [`agentrol-mark.svg`](assets/brand/agentrol-mark.svg) | The mark alone: icon, avatar, from 20 px up |
| [`agentrol-mark-16.svg`](assets/brand/agentrol-mark-16.svg) | The mark redrawn on a 16 × 16 pixel grid, for 16 px only |
| [`agentrol-glyph.svg`](assets/brand/agentrol-glyph.svg) | The mark without its tile, for placing directly on Plum |
| [`agentrol-mark-mono-dark.svg`](assets/brand/agentrol-mark-mono-dark.svg) | One colour (Ink), for print |
| [`agentrol-mark-mono-light.svg`](assets/brand/agentrol-mark-mono-light.svg) | One colour (Paper), for dark or photographic backgrounds |
| [`agentrol-wordmark.svg`](assets/brand/agentrol-wordmark.svg) / [`-dark`](assets/brand/agentrol-wordmark-dark.svg) | The name alone (Ink / Cream) |
| [`png/`](assets/brand/png/agentrol-128.png) | Raster mark: 16, 24, 32, 48, 64, 128, 256, 512 px |
| [`png/agentrol-social-preview.png`](assets/brand/png/agentrol-social-preview.png) | GitHub social preview, 1280 × 640 ([source](assets/brand/source/agentrol-social-preview.svg)) |

The SVGs contain no fonts (the wordmark is outlined), scripts, or editor data. The PNGs
carry no metadata. `make check` verifies both.

## 3. Construction

Drawn on a **100 × 100 unit** grid:

| Element | Geometry |
|---|---|
| Tile | Inset 4 on all sides (92 × 92), corner radius 22 |
| Ring | Centre (50, 27), radius 8.5, stroke 5, Apricot |
| Lines | Stroke 4.5; stem at x = 50 from y = 38; crossbar at y = 47 from x = 27 to 73, corner radius 4.5 |
| Blocks | 16 × 25, radius 3.5, top at y = 57, centres at x = 27, 50, and 73 |

The logo follows the proportions of the sister projects: next to the 100-high mark the
name is set at 94.33 px, the first letter starts 33 units after the tile, and the baseline
is at y = 72.92. The whole logo is 494.96 × 100.

## 4. Colour

| Name | Hex | Role |
|---|---|---|
| **Plum** | `#4A2545` | Tile, brand background |
| **Cream** | `#EFE4CE` | Blocks, wordmark on dark |
| **Apricot** | `#F0A04B` | The ring: the single accent |
| **Line** | `#A2918F` | Connecting lines (Cream at about 53% over Plum) |
| **Ink** | `#2A2A2E` | Wordmark and text on light |
| **Paper** | `#FBF7EF` | Light background |

| Foreground on background | Contrast (WCAG 2) | OK for |
|---|---|---|
| Ink on Paper | 13.4 : 1 | All text |
| Plum on Paper | 12.0 : 1 | All text |
| Cream on Ink | 11.3 : 1 | All text |
| Cream on Plum | 10.1 : 1 | All text |
| Apricot on Plum | 6.0 : 1 | All text |
| Line on Plum | 4.3 : 1 | Graphics only |
| Apricot on Paper | 2.0 : 1 | **Never** |

## 5. Type and name

- **Typeface:** [Space Grotesk](https://github.com/floriankarsten/space-grotesk) (SIL Open
  Font License). The wordmark uses weight 600 with −2% tracking.
- The name is always lowercase: **agentrol**. Use the supplied wordmark rather than typing it.

## 6. Use and don't

- Leave clear space of a quarter of the mark's height around the logo.
- Show the full logo at least 24 px high. Below that, use the mark alone.
- On photos and busy or mid-tone backgrounds, use a one-colour mark.
- Don't recolour, stretch, or rotate the mark, and don't add gradients, shadows, or outlines.
- Don't change the number or size of the blocks. They must stay equal.

## 7. Making other sizes

Any SVG program can make other sizes from the SVG files, for example:

```bash
inkscape docs/assets/brand/agentrol-mark.svg -w 1024 -o agentrol-1024.png
```

Inkscape adds a software note to its PNGs. Remove it before committing, because
`make check` refuses it. GitHub does not read the social preview from the repository.
Upload it once under Settings › Social preview.
