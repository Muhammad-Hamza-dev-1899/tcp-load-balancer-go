#!/usr/bin/env python3
"""Record scripts/run_demo.sh as a video.

Runs the demo for real and timestamps every line from three live sources:
the demo script, `bin/status` (every 500 ms) and `docker logs -f lb` (health lines).
The captured text is then drawn with Pillow and encoded with ffmpeg. The run plays at
real speed (no speed-up, no cuts) and pauses for the explanations in demo_narration.py.

  python3 scripts/record_demo.py                # record + render
  python3 scripts/record_demo.py --render-only  # redraw the last recording
"""
import argparse, json, os, subprocess, sys, textwrap, threading, time
from pathlib import Path

from PIL import Image, ImageColor, ImageDraw, ImageFont

import demo_narration as narration

ROOT = Path(__file__).resolve().parent.parent
EVENTS = ROOT / "results/demo/events.json"
OUT = ROOT / "docs/report/demo.mp4"
W, H, FPS = 1920, 1080, 10
FONTS = "/usr/share/fonts/truetype/dejavu"
BG, PANE, FG = "#0f1420", "#171d2b", "#d7dce5"
DIM, GREEN, RED, BLUE, YELLOW = "#7f8aa0", "#5fd38d", "#ff6b6b", "#7ab8ff", "#f2c14e"
OLD, EDGE = "#4d566a", "#39435a"  # text of earlier parts; idle lines and dots


def record():
    subprocess.run(["go", "build", "-o", "bin/", "./cmd/..."], cwd=ROOT, check=True)
    subprocess.run(["docker", "compose", "-f", "deploy/docker-compose.yml", "down", "-t", "1"],
                   cwd=ROOT, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    events, lock, stop, t0 = [], threading.Lock(), threading.Event(), time.time()

    def add(src, text):
        with lock:
            events.append([round(time.time() - t0, 3), src, text])

    def status():
        while not stop.is_set():
            began = time.time()
            r = subprocess.run(["bin/status", "-timeout", "400ms"], cwd=ROOT, capture_output=True, text=True)
            add("status", r.stdout if r.returncode == 0 else r.stderr)
            stop.wait(max(0.0, 0.5 - (time.time() - began)))

    def logs():
        since = str(t0)
        while not stop.is_set():
            p = subprocess.Popen(["docker", "logs", "-f", "--since", since, "lb"], text=True,
                                 stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
            procs[:] = [p]
            for line in p.stdout:
                if "health: ts=" in line or "lb listening" in line:
                    add("log", line.rstrip())
            p.wait()
            since = str(time.time() - 0.2)  # container replaced: re-attach to the new one
            stop.wait(0.2)

    procs = []
    threads = [threading.Thread(target=f, daemon=True) for f in (status, logs)]
    for t in threads:
        t.start()
    demo = subprocess.Popen(["bash", "scripts/run_demo.sh"], cwd=ROOT, text=True, bufsize=1,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    for line in demo.stdout:
        line = line.rstrip("\n")
        add("demo", line)
        print(f"{time.time() - t0:6.1f} {line}", flush=True)
        if "Demo complete" in line:
            stop.set()
    code = demo.wait()
    stop.set()
    for p in procs:
        p.terminate()
    EVENTS.parent.mkdir(parents=True, exist_ok=True)
    EVENTS.write_text(json.dumps({"started": time.strftime("%Y-%m-%d %H:%M:%S %Z", time.localtime(t0)),
                                  "exit": code, "events": events}))
    if code:
        sys.exit(f"demo script failed with exit code {code}")


class Recording:
    """Lookup helpers over the captured events, used to anchor the explanations."""

    def __init__(self, data):
        self.events = data["events"]
        self.part, n = [], 0
        for _, src, text in self.events:
            if src == "demo" and text.startswith("=== ") and text[4].isdigit():
                n = int(text[4])
            self.part.append(n)
        self.runs = []
        for _, src, text in self.events:
            if src != "demo":
                continue
            if text.startswith("Mode="):
                self.runs.append({"counts": {}, "p50": "0", "p95": "0", "p99": "0"})
            elif text.startswith("Requests:"):
                v = dict(w.split("=") for w in text.split()[1:])
                self.runs[-1].update(total=int(v["total"]), ok=int(v["ok"]), failed=int(v["failed"]),
                                     elapsed=v["elapsed"].rstrip("s"))
            elif text.startswith("Throughput:"):
                self.runs[-1]["rps"] = f"{float(text.split()[1]):.0f}"
            elif text.startswith("Latency") and "n/a" not in text:
                self.runs[-1].update({k: f"{float(v):.0f}" for k, v in (w.split("=") for w in text.split()[2:])})
            elif text.startswith("Per-backend") and "=" in text:
                self.runs[-1]["counts"] = {k: int(v) for k, v in (w.split("=") for w in text.split()[2:])}

    def time(self, i):
        return self.events[i][0]

    def find(self, src, text, part, nth=0):
        hits = [i for i, e in enumerate(self.events) if self.part[i] == part and e[1] == src and text in e[2]]
        return hits[nth] if len(hits) > nth else None

    def next_status(self, i, n=1):
        """Index of the n-th status refresh after event i."""
        if i is None:
            return None
        hits = [j for j in range(i + 1, len(self.events)) if self.events[j][1] == "status"]
        return hits[n - 1] if len(hits) >= n else None

    def busy_status(self, part, row):
        """The first refresh in this part where a backend has 10 or more active connections."""
        for i, (_, src, text) in enumerate(self.events):
            rows = text.splitlines()[2:]
            if src == "status" and self.part[i] == part and len(rows) > row and int(rows[row].split()[2]) >= 10:
                return i, int(rows[row].split()[2])
        return None


def reading_time(*texts):
    return 1.0 + sum(len(t.split()) for t in texts) / 3.8


def render():
    data = json.loads(EVENTS.read_text())
    rec = Recording(data)
    events = rec.events
    end = next(t for t, s, x in events if s == "demo" and "Demo complete" in x)
    steps = narration.build(rec)
    fonts = {}

    def font(size, face="Mono"):
        if (size, face) not in fonts:
            fonts[size, face] = ImageFont.truetype(f"{FONTS}/DejaVuSans{face}.ttf", size)
        return fonts[size, face]

    MONO, BOLD, SANS, MBOLD = "Mono", "-Bold", "", "Mono-Bold"

    def wrap(text, cols):
        return textwrap.wrap(text, cols, replace_whitespace=False, drop_whitespace=False,
                             break_on_hyphens=False) or [""]

    def wrap_px(text, fnt, width):
        lines, cur = [], ""
        for word in text.split():
            trial = f"{cur} {word}".strip()
            if cur and fnt.getlength(trial) > width:
                lines.append(cur)
                cur = word
            else:
                cur = trial
        return lines + [cur]

    def para(d, x, y, text, fnt, width, fill=FG, lead=1.4):
        for line in wrap_px(text, fnt, width):
            d.text((x, y), line, font=fnt, fill=fill)
            y += fnt.size * lead
        return y

    def pane(d, box, number, title, detail):
        d.rounded_rectangle(box, 10, fill=PANE)
        x = box[0] + 16
        for text, face, col in ((number, BOLD, YELLOW), (title, BOLD, "#ffffff"), (detail, MONO, DIM)):
            d.text((x, box[1] + 9), text, font=font(17, face), fill=col)
            x += font(17, face).getlength(text) + 14

    def state_line(d, x, y, line, size, fill=FG):
        d.text((x, y), line, font=font(size), fill=fill)
        for word, col in (("DOWN", RED), ("UP", GREEN)):
            i = line.find(word)
            if i >= 0:
                d.text((x + i * font(size).getlength("M"), y), word, font=font(size, MBOLD), fill=col)
                break

    def backend_rows(status):
        rows = [r.split() for r in status.splitlines()[2:]]
        return [(r[1], int(r[2])) for r in rows if len(r) > 3] or [("?", 0)] * 4

    def diagram(d, box, backends, title):
        """Clients -> load balancer -> backends, coloured by the state in the status table."""
        x0, y0, x1, y1 = box
        d.rounded_rectangle(box, 10, fill=PANE)
        d.text((x0 + 16, y0 + 9), title, font=font(17, BOLD), fill="#ffffff")
        top, step = y0 + 42, (y1 - y0 - 50) / 4
        mid = top + 2 * step - 4
        busy = any(n for _, n in backends)
        cx, lx, bx, w = x0 + 16, x0 + (x1 - x0) * 0.33, x1 - 226, 130

        def node(x, y, wd, h, lines, col):
            d.rounded_rectangle((x, y - h / 2, x + wd, y + h / 2), 8, fill=BG, outline=col, width=3)
            for i, line in enumerate(lines):
                f = font(17, BOLD)
                d.text((x + wd / 2, y + (i - (len(lines) - 1) / 2) * 22), line, font=f, fill="#ffffff", anchor="mm")

        d.line((cx + 110, mid, lx, mid), fill=BLUE if busy else EDGE, width=5 if busy else 2)
        for i, (state, active) in enumerate(backends):
            y = top + step * i + step / 2 - 4
            col = {"UP": GREEN, "DOWN": RED}.get(state, DIM)
            d.line((lx + w, mid, bx, y), fill=BLUE if active else EDGE, width=min(2 + 2 * active, 12) if active else 2)
            node(bx, y, 210, step - 9, [f"backend-{i + 1}  {state}"], col)
            if active:
                px, py = bx - 40, y + (mid - y) * 0.17
                d.ellipse((px - 17, py - 15, px + 17, py + 15), fill=BLUE)
                d.text((px, py), str(active), font=font(16, BOLD), fill=BG, anchor="mm")
        node(cx, mid, 110, 60, ["Clients"], BLUE)
        node(lx, mid, w, 84, ["Load", "balancer"], YELLOW)

    def frame(st, step=None, paused=False):
        """One picture. step is the explanation being shown while paused."""
        im = Image.new("RGB", (W, H), BG)
        d = ImageDraw.Draw(im)
        boxes = {"t2": (20, 78, 1190, 306), "dia": (1205, 78, W - 20, 306),
                 "t1": (20, 320, 1190, 862), "t3": (1205, 320, W - 20, 862)}
        # header: part, progress, live/paused
        d.text((30, 18), st["caption"], font=font(30, BOLD), fill="#ffffff")
        for i in range(1, 9):
            x = 1290 + i * 28
            d.ellipse((x - 9, 28, x + 9, 46), fill=YELLOW if i == st["part"] else DIM if i < st["part"] else EDGE)
        label, col = ("II  PAUSED TO EXPLAIN", YELLOW) if paused else ("LIVE, real speed", GREEN)
        d.text((W - 30, 37), label, font=font(20, BOLD), fill=col, anchor="rm")

        # terminal 2: status table
        pane(d, boxes["t2"], "TERMINAL 2", "Live status", "bin/status, every 500 ms")
        cw, table = font(19).getlength("M"), st["status"].splitlines()[:7]
        for i, line in enumerate(table):
            y = 116 + i * 29
            if i > 1:
                state_line(d, 36, y, line, 19)
            else:
                d.text((36, y), line[:100], font=font(19), fill=BLUE)
        diagram(d, boxes["dia"], backend_rows(st["status"]), "What the load balancer sees  (number = active connections)")

        # terminal 1: commands; lines of earlier parts are dimmed
        pane(d, boxes["t1"], "TERMINAL 1", "Commands", "scripts/run_demo.sh")
        rows1 = [(r, p == st["part"]) for line, p in st["demo"] for r in wrap(line, int(1135 / cw))][-19:]
        for i, (line, now) in enumerate(rows1):
            col = (OLD if not now else YELLOW if line.startswith("===") else DIM if line.startswith("#")
                   else GREEN if line.startswith("$") else FG)
            d.text((36, 356 + i * 26), line, font=font(19), fill=col)

        # terminal 3: health log
        pane(d, boxes["t3"], "TERMINAL 3", "Health log", "docker logs -f lb")
        rows3 = [(r, p == st["part"], n) for n, (line, p) in enumerate(st["log"])
                 for r in wrap(line.split("health: ")[-1], int(665 / font(16).getlength("M")))][-22:]
        for i, (line, now, _) in enumerate(rows3):
            y = 356 + i * 22.5
            if "state=" in line and now:
                state_line(d, 1221, y, line, 16)
            else:
                d.text((1221, y), line, font=font(16), fill=FG if now else OLD)

        # caption band
        d.rounded_rectangle((20, 876, W - 20, H - 14), 10, fill="#22304d")
        said = st["said"]
        if said:
            d.text((44, 888), said["head"], font=font(30, BOLD), fill=YELLOW)
            y = para(d, 44, 935, said["body"], font(26, SANS), W - 88, "#ffffff", 1.36)
            assert y < H - 14, f"caption too long: {said['head']}"

        # highlights
        def mark(x0, y0, x1, y1):
            d.rounded_rectangle((x0, y0, x1, y1), 8, outline=YELLOW, width=4)

        if step and step["kind"] == "say" or not step and said:
            for h in (step or said)["hl"] if (step or said)["part"] == st["part"] else []:
                if isinstance(h, str):
                    mark(*boxes[h])
                elif h[0] == "row" and len(table) > 2 + h[1]:
                    y = 116 + (2 + h[1]) * 29
                    mark(28, y - 4, 1180, y + 27)
                elif h[0] == "col" and len(table) > 2:
                    i = table[1].index(h[1])
                    x = 36 + i * cw
                    mark(x - 8, 116 + 29 - 4, x + (len(h[1])) * cw + 8, 116 + 6 * 29 - 1)
                elif h[0] == "t1":
                    hit = [i for i, (line, now) in enumerate(rows1) if now and h[1] in line]
                    if hit:
                        mark(28, 353 + hit[-1] * 26, 1180, 353 + (hit[-1] + h[2]) * 26 + 2)
                elif h[0] == "t3last" and rows3:
                    hit = [i for i, r in enumerate(rows3) if r[2] == rows3[-1][2]]
                    mark(1213, 352 + hit[0] * 22.5, W - 28, 356 + (hit[-1] + 1) * 22.5)

        # command breakdown
        if step and step["kind"] == "cmd":
            im = Image.blend(im, Image.new("RGB", (W, H), BG), 0.72)
            d = ImageDraw.Draw(im)
            n = len(step["rows"])
            top = 540 - (230 + n * 76) / 2
            d.rounded_rectangle((110, top, W - 110, top + 230 + n * 76), 16, fill=PANE, outline=YELLOW, width=3)
            d.text((160, top + 28), "COMMAND IN TERMINAL 1", font=font(20, BOLD), fill=YELLOW)
            d.text((160, top + 60), step["title"], font=font(38, BOLD), fill="#ffffff")
            d.rounded_rectangle((150, top + 122, W - 150, top + 182), 8, fill=BG)
            size = 28
            while font(size).getlength("$ " + step["command"]) > W - 350:
                size -= 1
            d.text((170, top + 152), "$ " + step["command"], font=font(size, MBOLD), fill=GREEN, anchor="lm")
            left = 200 + max(font(25, MBOLD).getlength(a) for a, _ in step["rows"])
            for i, (a, b) in enumerate(step["rows"]):
                y = top + 212 + i * 76
                d.text((160, y), a, font=font(25, MBOLD), fill=GREEN)
                para(d, left, y, b, font(25, SANS), W - 150 - left, "#ffffff", 1.25)
        return im.tobytes()

    def blank(title, sub=""):
        im = Image.new("RGB", (W, H), BG)
        d = ImageDraw.Draw(im)
        d.text((90, 60), title, font=font(46, BOLD), fill="#ffffff")
        d.text((90, 128), sub, font=font(26, SANS), fill=DIM)
        return im, d

    def title_card():
        im = Image.new("RGB", (W, H), BG)
        d = ImageDraw.Draw(im)
        for y, size, face, col, text in (
            (310, 58, BOLD, "#ffffff", "TCP Load Balancer"),
            (385, 58, BOLD, "#ffffff", "with Health Checks and Failover"),
            (500, 30, SANS, FG, "Shunzab Asad (546167)  ·  Muhammad Hamza (546261)"),
            (550, 24, SANS, DIM, "EE 347 Computer Networks  ·  NUST SEECS  ·  Fall 2026"),
            (680, 24, SANS, DIM, f"Real run recorded {data['started']}."),
        ):
            d.text((160, y), text, font=font(size, face), fill=col)
        return im.tobytes()

    def system_card():
        im, d = blank("What is this system?", "Many clients, one address, four servers. If a server fails, clients should hardly notice.")
        diagram(d, (90, 190, W - 90, 540), [("UP", 1), ("UP", 1), ("DOWN", 0), ("UP", 1)], "Example: backend-3 has failed, so clients are sent to the other three")
        for i, (word, text) in enumerate(narration.GLOSSARY):
            d.text((90, 585 + i * 88), word, font=font(28, BOLD), fill=YELLOW)
            para(d, 370, 587 + i * 88, text, font(26, SANS), W - 460, "#ffffff", 1.3)
        return im.tobytes()

    def terminals_card():
        im, d = blank("Why are there three terminals?", "They all show the same moment from three sides: what we do, what changes, and why it changes.")
        w = 565
        for i, (num, name, command, role, lines) in enumerate(narration.TERMINALS):
            x = 90 + i * (w + 22)
            d.rounded_rectangle((x, 200, x + w, 890), 14, fill=PANE)
            d.text((x + 28, 225), num, font=font(24, BOLD), fill=YELLOW)
            d.text((x + 28, 260), name, font=font(38, BOLD), fill="#ffffff")
            d.rounded_rectangle((x + 20, 325, x + w - 20, 375), 8, fill=BG)
            d.text((x + 34, 350), "$ " + command, font=font(22 if len(command) < 36 else 21), fill=GREEN, anchor="lm")
            d.text((x + 28, 400), role, font=font(22, BOLD), fill=BLUE)
            y = 445
            for line in lines:
                y = para(d, x + 28, y, line, font(25, SANS), w - 56, "#ffffff", 1.36) + 18
            assert y < 890, f"card too long: {num}"
        para(d, 90, 925, "Example: we kill a server in Terminal 1, its row turns to DOWN in Terminal 2, and Terminal 3 "
             "tells us the exact time and the reason.", font(28, BOLD), W - 180, YELLOW)
        return im.tobytes()

    def end_card():
        im, d = blank("What we have shown", "All numbers come from the run you just watched.")
        for i, (a, b) in enumerate(narration.summary(rec)):
            y = 215 + i * 98
            d.rounded_rectangle((90, y, W - 90, y + 82), 10, fill=PANE)
            d.text((120, y + 41), a, font=font(29, BOLD), fill=GREEN, anchor="lm")
            d.text((490, y + 41), b, font=font(27, SANS), fill="#ffffff", anchor="lm")
        d.text((90, 935), "Repeat it yourself:", font=font(26, BOLD), fill=YELLOW)
        d.text((390, 937), "STEP=1 ./scripts/run_demo.sh", font=font(26), fill=GREEN)
        return im.tobytes()

    OUT.parent.mkdir(parents=True, exist_ok=True)
    tmp = OUT.with_suffix(".tmp.mp4")
    enc = subprocess.Popen(
        ["ffmpeg", "-y", "-loglevel", "error", "-f", "rawvideo", "-pix_fmt", "rgb24", "-s", f"{W}x{H}",
         "-r", str(FPS), "-i", "-", "-c:v", "libx264", "-preset", "veryfast", "-crf", "20",
         "-pix_fmt", "yuv420p", "-movflags", "+faststart", str(tmp)], stdin=subprocess.PIPE)
    written, chapters = 0, []

    def emit(img, frames=1):
        nonlocal written
        for _ in range(frames):
            enc.stdin.write(img)
        written += frames

    def pause(st, step, seconds):
        # Only the progress bar at the bottom changes, so the picture is drawn once.
        n = max(1, round(seconds * FPS))
        base = frame(st, step, True)[:-7 * W * 3]
        on, off = (bytes(ImageColor.getrgb(c)) for c in (YELLOW, EDGE))
        for i in range(n):
            done = W * i // n
            emit(base + (on * done + off * (W - done)) * 7)

    emit(title_card(), 6 * FPS)
    for name, card, seconds in (("What is this system?", system_card, 24), ("The three terminals", terminals_card, 32)):
        chapters.append((written, name))
        emit(card(), seconds * FPS)

    for s in steps:
        s["part"] = rec.part[s["at"]]
    # A step marked live is read partly while the recording goes on, so its pause is shorter.
    for i, s in enumerate(steps):
        if s["kind"] == "cmd":
            s["hold"] = 0.5 + reading_time(s["title"], *(x for row in s["rows"] for x in row))
        else:
            s["hold"] = reading_time(s["head"], s["body"])
            if s["live"]:
                until = rec.time(steps[i + 1]["at"]) if i + 1 < len(steps) else end
                s["hold"] = max(2.0, s["hold"] - (until - rec.time(s["at"])))
    waiting = {}
    for s in steps:
        waiting.setdefault(s["at"], []).append(s)

    st = dict(demo=[], log=[], status="", caption="Starting", part=0, said=None)
    k, img, dirty = 0, None, True
    for n in range(int(end * FPS)):
        while k < len(events) and events[k][0] <= n / FPS:
            _, src, text = events[k]
            st["part"] = rec.part[k]
            if src == "demo":
                st["demo"].append((text, st["part"]))
                if text.startswith("==="):
                    st["caption"] = "Part " + text[4:].replace(".", " of 8:", 1)
                    chapters.append((written, st["caption"]))
            elif src == "log":
                st["log"].append((text, st["part"]))
            else:
                st["status"] = text
            for s in waiting.get(k, []):
                if s["kind"] == "say":
                    st["said"] = s
                pause(st, s, s["hold"])
            k, dirty = k + 1, True
        if dirty:
            img, dirty = frame(st), False
        emit(img)
    chapters.append((written, "What we have shown"))
    emit(end_card(), 15 * FPS)
    enc.stdin.close()
    if enc.wait():
        sys.exit("ffmpeg failed")
    tmp.replace(OUT)
    for at, name in chapters:
        print(f"{at // FPS // 60}:{at // FPS % 60:02d}  {name}")
    print(f"wrote {OUT.relative_to(ROOT)} ({OUT.stat().st_size / 1e6:.1f} MB, {written / FPS:.0f} s)")


if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    ap.add_argument("--render-only", action="store_true")
    if not ap.parse_args().render_only:
        record()
    os.chdir(ROOT)
    render()
