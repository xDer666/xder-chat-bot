# -*- coding: utf-8 -*-
from PIL import Image, ImageDraw, ImageFont
import math

BOLD = 'C:/Windows/Fonts/msyhbd.ttc'
REG = 'C:/Windows/Fonts/msyh.ttc'

def F(path, size):
    return ImageFont.truetype(path, size)

f_title = F(BOLD, 44)
f_root = F(BOLD, 40)
f_root_sub = F(REG, 20)
f_branch = F(BOLD, 28)
f_item = F(REG, 24)
f_note = F(REG, 20)

RIGHT = [
    ('采集 · 听你说', '#2563EB', ['麦克风 16 kHz', '能量 VAD 自动切句', '回声消除（可开关）', '声纹：认得出是谁']),
    ('识别 · 听懂', '#7C3AED', ['SenseVoice 本地模型', '整段识别，说完才出字', '顺带听出语气与笑声']),
    ('思考 · 她想什么', '#D97706', ['人格提示词 + 记忆', '外部大模型', '工具调用']),
]
LEFT = [
    ('合成 · 说话', '#059669', ['Breeze 本地引擎 24 kHz', 'WebSocket 流式直送', '引擎自己按句切', '克隆音色 + 语气指令']),
    ('播放 · 出声', '#DC2626', ['WebAudio 连续排程', '变速不变调', '字幕跟着语音走']),
    ('存储 · 留下来', '#475569', ['chat.sqlite：消息、通话', '语音片段音频文件', '声纹档案']),
    ('还没做到 · 双工', '#DB2777', ['打断：要吼 → 开口就断', '转写：只在聆听 → 一直转', '说完：固定静音 → 模型判断', '识别：整段 → 流式', '回声：还没验证']),
]

PAD_X, BRANCH_H, ITEM_STEP, BLOCK_GAP = 26, 66, 44, 58
ROOT_W, ROOT_H = 230, 120
ARM = 200
DOT = 7

tmp = ImageDraw.Draw(Image.new('RGB', (10, 10)))

def tw(text, font):
    b = tmp.textbbox((0, 0), text, font=font)
    return b[2] - b[0]

def branch_width(title):
    return tw(title, f_branch) + PAD_X * 2

def block_height(b):
    return max(BRANCH_H, len(b[2]) * ITEM_STEP)

def side_height(brs):
    return sum(block_height(b) for b in brs) + BLOCK_GAP * (len(brs) - 1)

h_right = side_height(RIGHT)
h_left = side_height(LEFT)
max_item_r = max(tw(i, f_item) for b in RIGHT for i in b[2])
max_item_l = max(tw(i, f_item) for b in LEFT for i in b[2])
half_r = ARM + max(branch_width(b[0]) for b in RIGHT) + 46 + 18 + max_item_r + 52
half_l = ARM + max(branch_width(b[0]) for b in LEFT) + 46 + 18 + max_item_l + 52
half = int(max(half_r, half_l))
W = half * 2
H = max(h_right, h_left) + 300

img = Image.new('RGB', (W, H), '#FFFFFF')
d = ImageDraw.Draw(img)
cx, cy = W // 2, H // 2 + 18

def bez(p0, p1, p2, p3, n=44):
    pts = []
    for i in range(n + 1):
        t = i / n
        u = 1 - t
        pts.append((u**3*p0[0] + 3*u*u*t*p1[0] + 3*u*t*t*p2[0] + t**3*p3[0],
                    u**3*p0[1] + 3*u*u*t*p1[1] + 3*u*t*t*p2[1] + t**3*p3[1]))
    return pts

def dashed(draw, pts, color, width=3, dash=12, gap=9):
    on, acc = True, 0.0
    for i in range(len(pts) - 1):
        x0, y0 = pts[i]; x1, y1 = pts[i+1]
        seg = math.hypot(x1-x0, y1-y0)
        if seg == 0: continue
        pos = 0.0
        while pos < seg:
            step = (dash if on else gap) - acc
            take = min(step, seg - pos)
            if on:
                p = pos / seg; q = (pos + take) / seg
                draw.line([(x0+(x1-x0)*p, y0+(y1-y0)*p), (x0+(x1-x0)*q, y0+(y1-y0)*q)], fill=color, width=width)
            pos += take; acc += take
            if acc >= (dash if on else gap) - 1e-9:
                on = not on; acc = 0.0

def draw_side(brs, side):
    total = side_height(brs)
    y = cy - total // 2
    for title, color, items in brs:
        bw = branch_width(title)
        bh = block_height((title, color, items))
        if side == 'right':
            bx = cx + ARM
            d.rounded_rectangle([bx, y, bx + bw, y + BRANCH_H], radius=18, fill=color)
            d.text((bx + bw // 2, y + BRANCH_H // 2), title, font=f_branch, fill='white', anchor='mm')
            edge = (bx + bw, y + BRANCH_H // 2)
        else:
            bx = cx - ARM - bw
            d.rounded_rectangle([bx, y, bx + bw, y + BRANCH_H], radius=18, fill=color)
            d.text((bx + bw // 2, y + BRANCH_H // 2), title, font=f_branch, fill='white', anchor='mm')
            edge = (bx, y + BRANCH_H // 2)
        for i, item in enumerate(items):
            iy = y + 18 + i * ITEM_STEP
            if side == 'right':
                dot = (bx + bw + 46, iy)
                pts = bez(edge, (edge[0] + 60, edge[1]), (dot[0] - 60, dot[1]), dot)
                dashed(d, pts, color) if color == '#DB2777' else d.line(pts, fill=color, width=3, joint='curve')
                d.ellipse([dot[0]-DOT, dot[1]-DOT, dot[0]+DOT, dot[1]+DOT], fill=color)
                d.text((dot[0] + 18, iy), item, font=f_item, fill='#334155', anchor='lm')
            else:
                dot = (bx - 46, iy)
                pts = bez(edge, (edge[0] - 60, edge[1]), (dot[0] + 60, dot[1]), dot)
                dashed(d, pts, color) if color == '#DB2777' else d.line(pts, fill=color, width=3, joint='curve')
                d.ellipse([dot[0]-DOT, dot[1]-DOT, dot[0]+DOT, dot[1]+DOT], fill=color)
                d.text((dot[0] - 18, iy), item, font=f_item, fill='#334155', anchor='rm')
        y += bh + BLOCK_GAP

draw_side(RIGHT, 'right')
draw_side(LEFT, 'left')

d.rounded_rectangle([cx - ROOT_W//2, cy - ROOT_H//2, cx + ROOT_W//2, cy + ROOT_H//2], radius=26, fill='#0F172A')
d.text((cx, cy - 16), '语音插件', font=f_root, fill='white', anchor='mm')
d.text((cx, cy + 26), '本地 · 全离线', font=f_root_sub, fill='#94A3B8', anchor='mm')

d.text((cx, 46), '语音插件 · 架构一览', font=f_title, fill='#0F172A', anchor='mm')
d.text((cx, H - 46), '语音条 = 按住说  ·  实时通话 = 麦克风一直开着  ·  两条线共用同一套采集与合成', font=f_note, fill='#64748B', anchor='mm')

import os
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
img.save(os.path.join(ROOT, 'docs', 'voice-architecture.png'))
print('OK', W, H)
