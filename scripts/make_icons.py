#!/usr/bin/env python3
"""Regenerates every logo and icon file from one source picture (needs Pillow and numpy).

    python3 scripts/make_icons.py [source.png]

The source is the full logo (round mark above the "nestNas" word) in white on a dark
background; by default assets/brand/logo.png. With a different source it is first cropped and
centered into assets/brand/logo.png. Writes:

  assets/brand/logo.png          the full logo, cropped and centered on its dark background
  assets/brand/logo-mark.png     the round mark alone, white on transparent (1024 px)
  assets/brand/icon-1024.png     the app icon: the mark centered on a dark rounded tile
  internal/web/icon.png, icon-512.png, mark.png, favicon.svg
  desktop/icon.png
  site/apple-touch-icon.png, site/logo-mark.png, site/favicon.svg
"""
import base64, io, os, sys
import numpy as np
from PIL import Image, ImageDraw, ImageFilter

ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..")
P = lambda rel: os.path.join(ROOT, rel)


def bright_rows_cols(gray, thr=140):
    m = gray > thr
    rows = np.where(m.any(1))[0]
    return m, rows


def crop_logo(src):
    """Crops the full logo (mark + word) with an even margin, centered; drops anything in the corners."""
    im = Image.open(src).convert("RGB")
    g = np.array(im.convert("L")).astype(int)
    h, w = g.shape
    m = g > 140
    # Ignore small marks near the edges (e.g. a watermark in a corner).
    m[:, int(w * 0.9):] = False
    m[:, :int(w * 0.1)] = False
    m[int(h * 0.95):, :] = False
    rows = np.where(m.any(1))[0]
    cols = np.where(m.any(0))[0]
    top, bottom, left, right = rows[0], rows[-1], cols[0], cols[-1]
    pad = int(0.12 * max(bottom - top, right - left))
    cx, cy = (left + right) / 2, (top + bottom) / 2
    half_w = (right - left) / 2 + pad
    half_h = (bottom - top) / 2 + pad
    box = [int(cx - half_w), int(cy - half_h), int(cx + half_w), int(cy + half_h)]
    box = [max(0, box[0]), max(0, box[1]), min(w, box[2]), min(h, box[3])]
    return im.crop(box)


def mark_alpha(logo):
    """The round mark (everything above the word) as a white-on-transparent square image."""
    g = np.array(logo.convert("L")).astype(float)
    m = g > 140
    rows = np.where(m.any(1))[0]
    gaps = [i for i in range(1, len(rows)) if rows[i] - rows[i - 1] > 20]
    end = rows[gaps[0] - 1] if gaps else rows[-1]
    top = rows[0]
    cols = np.where(m[top:end + 1].any(0))[0]
    left, right = cols[0], cols[-1]
    side = max(end - top, right - left) + 1
    cx, cy = (left + right) / 2, (top + end) / 2
    x0, y0 = int(round(cx - side / 2)), int(round(cy - side / 2))
    sub = g[max(0, y0):y0 + side, max(0, x0):x0 + side]
    a = np.clip((sub - 70) / (215 - 70), 0, 1)
    out = np.zeros((side, side, 4), np.uint8)
    out[..., :3] = 255
    out[: a.shape[0], : a.shape[1], 3] = (a * 255).astype(np.uint8)
    return Image.fromarray(out, "RGBA")


def tile(mark, size, rounded=True, fill=0.72):
    """The app icon: the mark centered on a dark tile with a soft light behind it."""
    S = 1024
    yy, xx = np.mgrid[0:S, 0:S]
    d = np.sqrt((xx - S / 2) ** 2 + (yy - S / 2) ** 2) / (S / 2 * 1.2)
    shade = (46 - 30 * np.clip(d, 0, 1)).astype(np.uint8)
    bg = np.stack([shade, shade, shade, np.full_like(shade, 255)], -1)
    img = Image.fromarray(bg, "RGBA")
    ms = int(S * fill)
    mk = mark.resize((ms, ms), Image.LANCZOS)
    img.alpha_composite(mk, ((S - ms) // 2, (S - ms) // 2))
    if rounded:
        mask = Image.new("L", (S * 4, S * 4), 0)
        ImageDraw.Draw(mask).rounded_rectangle([0, 0, S * 4 - 1, S * 4 - 1], radius=int(S * 4 * 0.22), fill=255)
        mask = mask.resize((S, S), Image.LANCZOS)
        img.putalpha(mask)
    return img.resize((size, size), Image.LANCZOS)


def png_bytes(img):
    b = io.BytesIO()
    img.save(b, "PNG", optimize=True)
    return b.getvalue()


def svg_wrap(img, label="NestNAS"):
    data = base64.b64encode(png_bytes(img)).decode()
    w, h = img.size
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {w} {h}" role="img" aria-label="{label}">'
            f'<image width="{w}" height="{h}" href="data:image/png;base64,{data}"/></svg>\n')


def save(img, rel):
    img.save(P(rel), optimize=True)
    print("wrote", rel, "%dx%d" % img.size)


if __name__ == "__main__":
    src = sys.argv[1] if len(sys.argv) > 1 else P("assets/brand/logo.png")
    if os.path.abspath(src) == os.path.abspath(P("assets/brand/logo.png")):
        logo = Image.open(src).convert("RGB")      # already cropped and centered
    else:
        logo = crop_logo(src)
        logo.thumbnail((1000, 1000), Image.LANCZOS)
        save(logo, "assets/brand/logo.png")
    mark = mark_alpha(logo)
    save(mark.resize((1024, 1024), Image.LANCZOS), "assets/brand/logo-mark.png")
    save(mark.resize((256, 256), Image.LANCZOS), "internal/web/mark.png")
    save(mark.resize((256, 256), Image.LANCZOS), "site/logo-mark.png")
    save(tile(mark, 1024), "assets/brand/icon-1024.png")
    save(tile(mark, 256), "internal/web/icon.png")
    save(tile(mark, 512), "internal/web/icon-512.png")
    save(tile(mark, 256), "desktop/icon.png")
    save(tile(mark, 180, rounded=False), "site/apple-touch-icon.png")
    fav = svg_wrap(tile(mark, 96, fill=0.84))         # bigger mark so it reads at 16-32 px
    for rel in ("internal/web/favicon.svg", "site/favicon.svg"):
        open(P(rel), "w").write(fav)
        print("wrote", rel, len(fav), "bytes")
