#!/usr/bin/env python3
"""Rebuild the Han icon glyph atlas from google/fonts ofl/notosanssc.

Optional maintainer tool. Requires Pillow and fonttools. Normal builds use
the checked-in atlas and do not require the source font or these packages.
Source font Git blob: fb0637bafbcd804fe32152370a1225990745b4bc.
"""

import argparse
import gzip
import struct
import unicodedata
from pathlib import Path

from fontTools.ttLib import TTFont
from PIL import Image, ImageDraw, ImageFont


SIDE = 40
OUTPUT = Path(__file__).resolve().parents[1] / "internal/icons/fonts/han.bin.gz"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("font", type=Path, help="Path to the Noto Sans SC variable TTF")
    args = parser.parse_args()
    with TTFont(args.font) as source:
        codepoints = sorted(value for value in source.getBestCmap()
                            if value == 0x3007 or unicodedata.name(chr(value), "").startswith(
                                ("CJK UNIFIED IDEOGRAPH-", "CJK COMPATIBILITY IDEOGRAPH-")))
    font = ImageFont.truetype(str(args.font), SIDE - 2)
    font.set_variation_by_axes([650])
    records = bytearray()
    for codepoint in codepoints:
        glyph = chr(codepoint)
        left, top, right, bottom = font.getbbox(glyph)
        mask = Image.new("L", (SIDE, SIDE))
        xy = ((SIDE - right - left) // 2, (SIDE - bottom - top) // 2)
        ImageDraw.Draw(mask).text(xy, glyph, font=font, fill=255)
        pixels = mask.tobytes()
        records.extend(struct.pack("<I", codepoint))
        for offset in range(0, len(pixels), 4):
            a, b, c, d = (min(3, (pixel + 42) // 85) for pixel in pixels[offset:offset + 4])
            records.append((a << 6) | (b << 4) | (c << 2) | d)
    OUTPUT.parent.mkdir(parents=True, exist_ok=True)
    OUTPUT.write_bytes(gzip.compress(records, mtime=0))
    print(f"{len(codepoints)} Han glyphs written to {OUTPUT.name}")


if __name__ == "__main__":
    main()
