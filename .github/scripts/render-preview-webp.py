#!/usr/bin/env python3
"""
Сборка 60 FPS 100% lossless (VP8L) анимированного превью .github/assets/preview.webp
напрямую из @2x скриншотов панели без промежуточного JPEG/H.264 сжатия и без мыльного зума.
"""
import os
import sys
from PIL import Image, ImageDraw, ImageFilter

W_PANEL, H_PANEL = 1280, 800
PAD = 24
W, H = W_PANEL + PAD * 2, H_PANEL + PAD * 2
CUR_PATH = [
    (6.4, 2.0),
    (6.4, 18.9),
    (10.4, 15.1),
    (12.9, 20.9),
    (15.7, 19.7),
    (13.2, 13.9),
    (18.6, 13.9),
]
STAGE_FALLBACK_Y = {
    "dashboard-dark": 145,
    "config-dark": 182,
    "proxies-dark": 266,
    "services-dark": 499,
}


def build_studio_frame():
    bg = Image.new("RGBA", (W, H), (7, 9, 12, 255))
    glow = Image.new("RGBA", (W // 4, H // 4), (0, 0, 0, 0))
    ImageDraw.Draw(glow).ellipse(
        [10, 5, W // 4 - 10, H // 4 - 5], fill=(41, 194, 240, 32)
    )
    glow = glow.filter(ImageFilter.GaussianBlur(26)).resize((W, H), Image.BILINEAR)
    bg = Image.alpha_composite(bg, glow)

    sh = Image.new("RGBA", (W, H), (0, 0, 0, 0))
    ImageDraw.Draw(sh).rounded_rectangle(
        [PAD, PAD + 6, PAD + W_PANEL, PAD + H_PANEL + 6],
        radius=14,
        fill=(0, 0, 0, 190),
    )
    bg = Image.alpha_composite(bg, sh.filter(ImageFilter.GaussianBlur(14)))

    win_mask = Image.new("L", (W_PANEL, H_PANEL), 0)
    ImageDraw.Draw(win_mask).rounded_rectangle(
        [0, 0, W_PANEL - 1, H_PANEL - 1], radius=12, fill=255
    )

    border = Image.new("RGBA", (W, H), (0, 0, 0, 0))
    ImageDraw.Draw(border).rounded_rectangle(
        [PAD - 1, PAD - 1, PAD + W_PANEL, PAD + H_PANEL],
        radius=13,
        outline=(148, 163, 184, 54),
        width=1,
    )
    return bg, win_mask, border


def build_cursor_sprite(size=26):
    aa, cpad = 4, 6
    scale = size * aa / 24.0
    box = (size + 2 * cpad) * aa
    pts = [
        ((x + cpad * 24.0 / size) * scale, (y + cpad * 24.0 / size) * scale)
        for x, y in CUR_PATH
    ]
    csh = Image.new("L", (box, box), 0)
    ImageDraw.Draw(csh).polygon([(x, y + 2 * scale) for x, y in pts], fill=125)
    cur = Image.new("RGBA", (box, box), (0, 0, 0, 0))
    cur.paste((0, 0, 0, 255), (0, 0), csh.filter(ImageFilter.GaussianBlur(2.4 * scale)))
    mask = Image.new("L", (box, box), 0)
    ImageDraw.Draw(mask).polygon(pts, fill=255)
    rim = mask.filter(ImageFilter.MaxFilter(2 * max(1, round(1.1 * scale)) + 1))
    cur.paste((255, 255, 255, 255), (0, 0), rim)
    cur.paste((12, 14, 18, 255), (0, 0), mask)
    sprite = cur.resize((box // aa, box // aa), Image.LANCZOS)
    return sprite, round(6.4 / 24 * size) + cpad, round(2.0 / 24 * size) + cpad


def render_single_pulse(age, total):
    t = age / total
    alpha = round(205 * (1 - t))
    if alpha <= 0:
        return None
    aa = 3
    radius = 7 + 23 * (1 - (1 - t) ** 2)
    rad_px = round(radius * aa)
    stroke = max(aa, round(2.2 * aa * (1 - 0.3 * t)))
    dim = 2 * rad_px + 2 * stroke
    ring = Image.new("RGBA", (dim, dim), (0, 0, 0, 0))
    ImageDraw.Draw(ring).ellipse(
        [stroke // 2, stroke // 2, dim - stroke // 2, dim - stroke // 2],
        outline=(41, 194, 240, alpha),
        width=stroke,
    )
    return ring.resize((dim // aa, dim // aa), Image.LANCZOS)


def build_pulse_sprites(total=20):
    return [render_single_pulse(age, total) for age in range(total)]


def is_active_cyan(rgb):
    r, g, b = rgb[:3]
    return b > 180 and g > 140 and r < 100


def detect_active_y(img_2x, fallback_y):
    ys = [
        y
        for y in range(100, min(1500, img_2x.height))
        if any(
            is_active_cyan(img_2x.getpixel((x, y)))
            for x in range(488, min(506, img_2x.width))
        )
    ]
    return round((min(ys) + max(ys)) / 4) if ys else fallback_y


def ease_in_out_cubic(t):
    return 4 * t * t * t if t < 0.5 else 1 - ((-2 * t + 2) ** 3) / 2


def resolve_stage_source(shots_dir, name):
    src_png = os.path.join(shots_dir, f"{name}.png")
    return src_png if os.path.exists(src_png) else os.path.join(shots_dir, f"{name}.webp")


def load_stages(shots_dir):
    bg, win_mask, border = build_studio_frame()
    names = list(STAGE_FALLBACK_Y.keys()) + ["dashboard-light"]
    stages, nav_y = {}, {}
    for name in names:
        src = Image.open(resolve_stage_source(shots_dir, name)).convert("RGBA")
        if name in STAGE_FALLBACK_Y:
            nav_y[name] = detect_active_y(src, STAGE_FALLBACK_Y[name])
        panel = src.resize((W_PANEL, H_PANEL), Image.LANCZOS)
        frame = bg.copy()
        frame.paste(panel, (PAD, PAD), win_mask)
        stages[name] = Image.alpha_composite(frame, border).convert("RGB")
    return stages, nav_y


class TimelineBuilder:
    def __init__(self, stages):
        self.stages = stages
        self.cursor, self.tip_dx, self.tip_dy = build_cursor_sprite(26)
        self.pulses = build_pulse_sprites(20)
        self.frames = []
        self.durations = []
        self.step = 0

    def next_frame_ms(self):
        ms = 16 if self.step % 3 == 2 else 17
        self.step += 1
        return ms

    def compose(self, stage_name, mx, my, pulse_age=None):
        out = self.stages[stage_name].copy()
        px, py = PAD + round(mx), PAD + round(my)
        if pulse_age is not None and 0 <= pulse_age < len(self.pulses):
            ring = self.pulses[pulse_age]
            if ring:
                out.paste(ring, (px - ring.width // 2, py - ring.height // 2), ring)
        out.paste(self.cursor, (px - self.tip_dx, py - self.tip_dy), self.cursor)
        return out

    def hold(self, stage_name, pos, ms):
        self.frames.append(self.compose(stage_name, pos[0], pos[1]))
        self.durations.append(ms)

    def glide_click(self, from_stage, to_stage, p0, p1, move_frames=44):
        ctrl_x = (p0[0] + p1[0]) / 2 + (24 if abs(p1[1] - p0[1]) > 30 else 8)
        ctrl_y = (p0[1] + p1[1]) / 2 - (12 if abs(p1[0] - p0[0]) > 40 else 0)
        for i in range(1, move_frames + 1):
            t = ease_in_out_cubic(i / move_frames)
            u = 1 - t
            x = u * u * p0[0] + 2 * u * t * ctrl_x + t * t * p1[0]
            y = u * u * p0[1] + 2 * u * t * ctrl_y + t * t * p1[1]
            self.frames.append(self.compose(from_stage, x, y))
            self.durations.append(self.next_frame_ms())
        for age in range(len(self.pulses)):
            self.frames.append(self.compose(to_stage, p1[0], p1[1], pulse_age=age))
            self.durations.append(self.next_frame_ms())


def render_timeline(stages, nav_y):
    tb = TimelineBuilder(stages)
    p_start = (560, 310)
    p_cfg = (104, nav_y["config-dark"])
    p_prx = (104, nav_y["proxies-dark"])
    p_svc = (104, nav_y["services-dark"])
    p_dash = (104, nav_y["dashboard-dark"])
    p_theme = (96, 705)

    tb.hold("dashboard-dark", p_start, 1100)
    tb.glide_click("dashboard-dark", "config-dark", p_start, p_cfg, 44)
    tb.hold("config-dark", p_cfg, 1050)
    tb.glide_click("config-dark", "proxies-dark", p_cfg, p_prx, 36)
    tb.hold("proxies-dark", p_prx, 1150)
    tb.glide_click("proxies-dark", "services-dark", p_prx, p_svc, 44)
    tb.hold("services-dark", p_svc, 1150)
    tb.glide_click("services-dark", "dashboard-dark", p_svc, p_dash, 46)
    tb.hold("dashboard-dark", p_dash, 750)
    tb.glide_click("dashboard-dark", "dashboard-light", p_dash, p_theme, 44)
    tb.hold("dashboard-light", p_theme, 1100)
    tb.glide_click("dashboard-light", "dashboard-dark", p_theme, p_theme, 14)
    tb.hold("dashboard-dark", p_theme, 550)
    return tb.frames, tb.durations


def resize_png_under_limit(src_png, dst_png, width, height, max_bytes=1024 * 1024):
    os.makedirs(os.path.dirname(os.path.abspath(dst_png)), exist_ok=True)
    img = Image.open(src_png).convert("RGB")
    resized = img.resize((width, height), Image.Resampling.LANCZOS)
    resized.save(dst_png, format="PNG", optimize=True, compress_level=9)
    size = os.path.getsize(dst_png)
    if size >= max_bytes:
        quantized = resized.quantize(colors=256, method=Image.Quantize.FASTOCTREE)
        quantized.save(dst_png, format="PNG", optimize=True, compress_level=9)
        size = os.path.getsize(dst_png)
    print(f"render-preview-webp: resized PNG {width}x{height} -> {dst_png} ({size / 1024:.1f} KB)")


def main():
    if len(sys.argv) >= 2 and sys.argv[1] == "--resize-png":
        if len(sys.argv) != 6:
            sys.exit(
                "Usage: render-preview-webp.py --resize-png <src-png> <dst-png> <width> <height>"
            )
        resize_png_under_limit(
            sys.argv[2], sys.argv[3], int(sys.argv[4]), int(sys.argv[5])
        )
        return
    if len(sys.argv) < 3:
        sys.exit("Usage: render-preview-webp.py <shots-dir> <out-webp>")
    shots_dir, out_webp = sys.argv[1], sys.argv[2]
    stages, nav_y = load_stages(shots_dir)
    frames, durations = render_timeline(stages, nav_y)
    os.makedirs(os.path.dirname(os.path.abspath(out_webp)), exist_ok=True)
    frames[0].save(
        out_webp,
        format="WEBP",
        save_all=True,
        append_images=frames[1:],
        duration=durations,
        loop=0,
        lossless=True,
        quality=80,
        method=3,
        kmin=90,
        kmax=180,
    )
    sz = os.path.getsize(out_webp)
    print(
        f"render-preview-webp: {len(frames)} frames (60fps lossless VP8L) -> {out_webp} ({sz / 1024 / 1024:.2f} MB)"
    )


if __name__ == "__main__":
    main()
