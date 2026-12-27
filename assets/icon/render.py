"""Renders the icon files from the SVG drawings in this folder.

    pip install resvg-py==0.6.0 pillow==13.0.0
    python assets/icon/render.py
"""

import io
import shutil
from pathlib import Path

import resvg_py
from PIL import Image

HERE = Path(__file__).resolve().parent
FAVICON = HERE.parents[1] / "site" / "static" / "favicon.svg"

# Up to this size the simpler drawing is easier to read.
SMALL_MAX = 48


def render(name, size):
    svg = (HERE / name).read_text()
    png = bytes(resvg_py.svg_to_bytes(svg_string=svg, width=size, height=size))
    return Image.open(io.BytesIO(png)).convert("RGBA")


def tile(size):
    return render("icon-small.svg" if size <= SMALL_MAX else "icon.svg", size)


def mac_tile(size):
    """Apple's icon grid leaves a margin: the tile is 824 of 1024 px."""
    inner = round(size * 824 / 1024 / 2) * 2
    drawing = "icon-small.svg" if size <= SMALL_MAX else "icon.svg"
    canvas = Image.new("RGBA", (size, size))
    canvas.paste(render(drawing, inner), ((size - inner) // 2,) * 2)
    return canvas


def save(name, sizes, draw):
    images = [draw(size) for size in sorted(sizes, reverse=True)]
    images[0].save(
        HERE / name,
        sizes=[image.size for image in images] if name.endswith(".ico") else None,
        append_images=images[1:],
    )


def main():
    tile(1024).save(HERE / "icon.png")
    save("rootcellar.ico", [16, 20, 24, 32, 40, 48, 64, 128, 256], tile)
    save("rootcellar.icns", [16, 32, 64, 128, 256, 512, 1024], mac_tile)

    black = render("tray.svg", 64)
    black.save(HERE / "tray-black.png")
    white = Image.new("RGBA", black.size, "white")
    white.putalpha(black.getchannel("A"))
    white.save(HERE / "tray-white.png")

    shutil.copyfile(HERE / "icon-small.svg", FAVICON)


if __name__ == "__main__":
    main()
