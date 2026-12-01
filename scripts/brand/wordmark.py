"""Compose the README banners from the Lemon-UNR wordmark and app icon.

The wordmarks (``assets/wordmark-{light,dark}.svg``) and the icon
(``assets/logo.svg``) are maintained as standalone design assets. This script
only lays them out side by side; it never redraws the lettering.

Run from the repository root:

    python scripts/brand/wordmark.py

It writes ``.github/readme/banner-{light,dark}.svg`` and needs only the
standard library.
"""

import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
ICON = 180
GAP = 26
WORDMARK_HEIGHT = 139
BRAND = "Lemon-UNR"


def _inner(svg: str) -> str:
    """Return the content between the outermost ``<svg>`` tags."""
    return re.sub(r"^.*?<svg[^>]*>", "", svg, flags=re.S).rsplit("</svg>", 1)[0]


def _view_box(svg: str) -> str:
    match = re.search(r'<svg[^>]*\bviewBox="([^"]+)"', svg)
    if not match:
        raise SystemExit("SVG is missing a viewBox")
    return match.group(1)


def banner(theme: str) -> str:
    logo = (ROOT / "assets/logo.svg").read_text(encoding="utf-8")
    wordmark = (ROOT / f"assets/wordmark-{theme}.svg").read_text(encoding="utf-8")
    logo_box = _view_box(logo)
    wordmark_box = _view_box(wordmark)
    _, _, wm_w, wm_h = (float(part) for part in wordmark_box.replace(",", " ").split())
    wm_width = round(WORDMARK_HEIGHT * wm_w / wm_h)
    width = ICON + GAP + wm_width + 6
    wm_y = round((ICON - WORDMARK_HEIGHT) / 2, 2)
    return (
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {width} {ICON}" '
        f'width="{width}" height="{ICON}" role="img" aria-label="{BRAND}">'
        f'<svg x="0" y="0" width="{ICON}" height="{ICON}" viewBox="{logo_box}">'
        f"{_inner(logo)}</svg>"
        f'<svg x="{ICON + GAP}" y="{wm_y}" width="{wm_width}" height="{WORDMARK_HEIGHT}" '
        f'viewBox="{wordmark_box}" role="img" aria-label="{BRAND}">'
        f"{_inner(wordmark)}</svg>"
        "</svg>\n"
    )


def main() -> None:
    for theme in ("light", "dark"):
        wordmark = ROOT / f"assets/wordmark-{theme}.svg"
        if not wordmark.is_file():
            raise SystemExit(f"missing wordmark: {wordmark}")
        out = ROOT / f".github/readme/banner-{theme}.svg"
        out.write_text(banner(theme), encoding="utf-8", newline="\n")
        print(f"wrote {out.relative_to(ROOT)}")


if __name__ == "__main__":
    main()
