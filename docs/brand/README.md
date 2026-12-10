# Backwatch brand kit

Logo and symbol assets for Backwatch. SVG is the source of truth; `png/` holds
rasterized exports for contexts that need bitmaps (e.g. the README, favicons).

## Palette

| Token        | Hex       | Use                         |
|--------------|-----------|-----------------------------|
| Blue         | `#2757FF` | Primary brand / dots        |
| Cyan         | `#0CCCF0` | Accent / the watching ring  |
| Ink          | `#040813` | Dark text, dark backgrounds |

## Variants

| File | When to use |
|------|-------------|
| `backwatch-logo-primary.*`     | Full logo on **light** backgrounds (dark wordmark) |
| `backwatch-logo-reverse.*`     | Full logo on **dark** backgrounds (solid ink panel) |
| `backwatch-logo-mono-white.*`  | White wordmark, transparent — dark backgrounds |
| `backwatch-logo-mono-black.*`  | Black wordmark, transparent — light backgrounds |
| `backwatch-logo-on-blue.*`     | Full logo on the brand blue |
| `backwatch-symbol-color.*`     | Just the mark (dots + ring), color |
| `backwatch-symbol-white.*`     | Just the mark, white |
| `backwatch-app-icon.*`         | Square app / favicon source |
| `backwatch-logo-overview.png`  | Contact sheet of all variants |

The README uses a `<picture>` element: `png/backwatch-logo-primary.png` in light
mode, `png/backwatch-logo-mono-white.png` in dark mode. The htmx dashboard (Hito
2, T5) should serve `backwatch-app-icon` as the favicon and a symbol variant in
the header.

## Trademark

These marks belong to Backwatch. "Proxmox" must never appear in the Backwatch
name, logo, binaries, or Docker images. Proxmox® is a registered trademark of
Proxmox Server Solutions GmbH; Backwatch is not affiliated with Proxmox.
