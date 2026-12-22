#!/usr/bin/env python3
"""Record scripts/run_demo.sh as a video.

Runs the demo for real and timestamps every line from three live sources:
the demo script, `bin/status` (every 500 ms) and `docker logs -f lb` (health lines).
The captured text is then drawn in real time (no speed-up, no edits) with Pillow
and encoded with ffmpeg.

  python3 scripts/record_demo.py                # record + render
  python3 scripts/record_demo.py --render-only  # redraw the last recording
"""
import argparse, json, os, subprocess, sys, textwrap, threading, time
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont

ROOT = Path(__file__).resolve().parent.parent
EVENTS = ROOT / "results/demo/events.json"
OUT = ROOT / "docs/report/demo.mp4"
W, H, FPS = 1920, 1080, 10
FONT = "/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf"
BG, PANE, FG = "#0f1420", "#171d2b", "#d7dce5"
DIM, GREEN, RED, BLUE, YELLOW = "#7f8aa0", "#5fd38d", "#ff6b6b", "#7ab8ff", "#f2c14e"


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


def render():
    data = json.loads(EVENTS.read_text())
    events = data["events"]
    end = next(t for t, s, x in events if s == "demo" and "Demo complete" in x) + 3
    f = {n: ImageFont.truetype(FONT, n) for n in (16, 19, 22, 30, 54)}
    cw = {n: f[n].getlength("M") for n in f}

    def wrap(text, cols):
        return textwrap.wrap(text, cols, replace_whitespace=False, drop_whitespace=False,
                             break_on_hyphens=False) or [""]

    def pane(d, box, title):
        d.rounded_rectangle(box, 10, fill=PANE)
        d.text((box[0] + 16, box[1] + 10), title, font=f[16], fill=DIM)

    def colour_state(d, x, y, line, size):
        d.text((x, y), line, font=f[size], fill=FG)
        for word, col in (("DOWN", RED), ("UP", GREEN)):
            i = line.find(word)
            if i >= 0:
                d.text((x + i * cw[size], y), word, font=f[size], fill=col)
                break

    def draw(caption, t, demo, status, log):
        im = Image.new("RGB", (W, H), BG)
        d = ImageDraw.Draw(im)
        d.text((30, 20), caption, font=f[30], fill="#ffffff")
        d.text((W - 130, 26), f"{int(t) // 60}:{int(t) % 60:02d}", font=f[22], fill=DIM)
        pane(d, (20, 75, W - 20, 300), "bin/status, every 500 ms")
        for i, line in enumerate(status.splitlines()[:7]):
            colour_state(d, 36, 110 + i * 26, line, 22) if i > 1 else d.text(
                (36, 110 + i * 26), line, font=f[22], fill=BLUE)
        pane(d, (20, 315, 1190, H - 20), "scripts/run_demo.sh")
        rows = [r for line in demo for r in wrap(line, int(1135 / cw[19]))][-27:]
        for i, line in enumerate(rows):
            col = (YELLOW if line.startswith("===") else DIM if line.startswith("#")
                   else GREEN if line.startswith("$") else FG)
            d.text((36, 350 + i * 25.5), line, font=f[19], fill=col)
        pane(d, (1205, 315, W - 20, H - 20), "docker logs -f lb  (health lines)")
        rows = [r for line in log for r in wrap(line.split("health: ")[-1], int(665 / cw[16]))][-32:]
        for i, line in enumerate(rows):
            if "state=" in line:
                colour_state(d, 1221, 350 + i * 21.5, line, 16)
            else:
                d.text((1221, 350 + i * 21.5), line, font=f[16], fill=FG)
        return im.tobytes()

    def card():
        im = Image.new("RGB", (W, H), BG)
        d = ImageDraw.Draw(im)
        for y, size, col, text in (
            (330, 54, "#ffffff", "TCP Load Balancer"),
            (405, 54, "#ffffff", "with Health Checks and Failover"),
            (520, 30, FG, "Shunzab Asad (546167)  ·  Muhammad Hamza (546261)"),
            (570, 22, DIM, "EE 347 Computer Networks  ·  NUST SEECS  ·  Fall 2026"),
            (690, 22, DIM, f"Real run recorded {data['started']}, shown at its original speed."),
            (725, 22, DIM, "Terminal output captured and drawn by scripts/record_demo.py."),
        ):
            d.text((160, y), text, font=f[size], fill=col)
        return im.tobytes()

    OUT.parent.mkdir(parents=True, exist_ok=True)
    enc = subprocess.Popen(
        ["ffmpeg", "-y", "-loglevel", "error", "-f", "rawvideo", "-pix_fmt", "rgb24", "-s", f"{W}x{H}",
         "-r", str(FPS), "-i", "-", "-c:v", "libx264", "-preset", "fast", "-crf", "20",
         "-pix_fmt", "yuv420p", "-movflags", "+faststart", str(OUT)], stdin=subprocess.PIPE)
    for frame in [card()] * (4 * FPS):
        enc.stdin.write(frame)
    demo, log, status, caption = [], [], "", "Starting"
    k, last, frame = 0, None, None
    for n in range(int(end * FPS)):
        t = n / FPS
        while k < len(events) and events[k][0] <= t:
            _, src, text = events[k]
            if src == "demo":
                demo.append(text)
                if text.startswith("==="):
                    caption = text[4:]
            elif src == "log":
                log.append(text)
            else:
                status = text
            k += 1
        key = (k, int(t))
        if key != last:
            frame, last = draw(caption, t, demo, status, log), key
        enc.stdin.write(frame)
    enc.stdin.close()
    if enc.wait():
        sys.exit("ffmpeg failed")
    print(f"wrote {OUT.relative_to(ROOT)} ({OUT.stat().st_size / 1e6:.1f} MB, {end + 4:.0f} s)")


if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    ap.add_argument("--render-only", action="store_true")
    if not ap.parse_args().render_only:
        record()
    os.chdir(ROOT)
    render()
