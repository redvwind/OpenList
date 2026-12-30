#!/usr/bin/env python3
"""Draw the OpenList library covers with Pillow."""
import argparse
import math
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont

COVERS = {
    'movie': ('电影', 'MOVIES', '#111f3f', '#080e22', '#5cbaff'),
    'tv': ('电视剧', 'TV SHOWS', '#0f3333', '#071a1e', '#50dcc8'),
    'anime': ('动漫', 'ANIME', '#331747', '#180a28', '#ffaadc'),
    'variety': ('综艺', 'VARIETY', '#47230f', '#241008', '#ffbd53'),
    'music': ('音乐', 'MUSIC', '#1d1d39', '#0e0e1e', '#aaa0ff'),
    'manju': ('漫剧', 'MANJU', '#33162b', '#180a14', '#ffd166'),
}
SIZE = (1280, 720)


def icon(draw, kind, color):
    def line(points, ink='white', width=16):
        draw.line(points, fill=ink, width=width)

    def star(x, y, radius, ink):
        points = []
        for i in range(10):
            a = math.pi * i / 5
            r = radius if i % 2 == 0 else radius * 0.42
            points.append((x + r * math.sin(a), y - r * math.cos(a)))
        draw.polygon(points, fill=ink)

    if kind == 'movie':
        draw.rounded_rectangle((470, 244, 810, 470), 16, outline='white', width=16)
        line((472, 340, 806, 340), width=10)
        draw.polygon([(462, 232), (818, 196), (825, 252), (469, 288)], fill='white')
        for i in range(4):
            x, y = 516 + i * 80, 282 - i * 8
            line((x, y, x + 38, y - 57), color, 12)
        draw.polygon([(615, 368), (615, 444), (680, 406)], fill=color)
    elif kind == 'tv':
        draw.rounded_rectangle((445, 205, 835, 475), 21, outline='white', width=16)
        for x in (540, 740):
            line((x, 110, 640, 205))
            draw.ellipse((x - 12, 98, x + 12, 122), fill=color)
        line((640, 470, 640, 506))
        line((560, 506, 720, 506))
        draw.polygon([(605, 285), (605, 395), (700, 340)], fill=color)
    elif kind == 'anime':
        star(640, 320, 150, color)
        star(470, 190, 42, 'white')
        star(825, 215, 34, 'white')
        star(790, 440, 29, '#d8cfe5')
        draw.ellipse((455, 420, 475, 440), fill='white')
    elif kind == 'variety':
        for y in (180, 225, 270):
            line((599, y, 681, y), color, 10)
        draw.rounded_rectangle((585, 120, 695, 330), 55, outline='white', width=16)
        draw.arc((520, 230, 760, 470), 0, 180, fill='white', width=16)
        line((640, 460, 640, 507))
        line((565, 507, 715, 507))
        star(480, 180, 31, color)
        star(810, 160, 24, 'white')
    elif kind == 'manju':
        draw.rounded_rectangle((465, 195, 815, 485), 18, outline='white', width=16)
        line((640, 195, 640, 485), width=12)
        star(715, 295, 48, color)
        draw.line((520, 270, 585, 270), fill='white', width=12)
        draw.line((520, 320, 585, 320), fill='white', width=12)
        draw.line((520, 370, 585, 370), fill='white', width=12)
        draw.line((520, 420, 585, 420), fill='white', width=12)
    else:
        line([(600, 410), (600, 150), (720, 184), (720, 444)])
        for x, y in ((560, 415), (680, 450)):
            draw.ellipse((x - 48, y - 30, x + 48, y + 30), fill=color)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--out', type=Path, required=True)
    parser.add_argument('--font', help='CJK font file (default Noto Sans CJK Bold)')
    parser.add_argument('--index', type=int, help='font collection face index')
    args = parser.parse_args()
    path = args.font or 'NotoSansCJK-Bold.ttc'
    face = args.index if args.index is not None else (0 if args.font else 2)
    try:
        fonts = [ImageFont.truetype(path, size, index=face) for size in (90, 34)]
    except OSError:
        parser.error('install Noto Sans CJK Bold or specify --font and --index')
    args.out.mkdir(parents=True, exist_ok=True)
    gradient = Image.linear_gradient('L').resize(SIZE)
    glow = Image.new('L', SIZE)
    pixels = glow.load()
    for y in range(90, 511):
        for x in range(430, 851):
            pixels[x, y] = max(0, round(78 * (1 - math.hypot(x - 640, y - 300) / 210)))
    for kind, (title, subtitle, top, bottom, accent) in COVERS.items():
        image = Image.composite(Image.new('RGB', SIZE, bottom),
                                Image.new('RGB', SIZE, top), gradient)
        image.paste('white', (0, 0, *SIZE), glow)
        draw = ImageDraw.Draw(image)
        icon(draw, kind, accent)
        for label, font, y in zip((title, subtitle), fonts, (576, 658)):
            left, upper, right, lower = draw.textbbox((0, 0), label, font=font)
            draw.text((640 - (left + right) // 2, y - (upper + lower) // 2),
                      label, font=font, fill='white')
        image.save(args.out / f'lib-{kind}.png')


if __name__ == '__main__':
    main()
