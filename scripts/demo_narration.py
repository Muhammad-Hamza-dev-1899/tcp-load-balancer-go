"""On-screen explanations for the demo video (used by scripts/record_demo.py).

build(rec) returns the explanations in order. Each one is anchored to a real event of the
recording, and every measured number in a caption is read from that recording, so a new
recording gets matching captions. An explanation whose anchor is missing is skipped.
"""

TERMINALS = [
    ("TERMINAL 1", "Commands", "scripts/run_demo.sh", "WE ACT HERE",
     ["Our script runs every command here: start the servers, send traffic, crash a server.",
      "Green lines starting with $ are commands. White lines are their output.",
      "It answers: what did we do, and did the clients get their replies?"]),
    ("TERMINAL 2", "Live status", "bin/status -interval 500ms", "WE SEE THE STATE HERE",
     ["A table from the load balancer, refreshed every 500 ms. One row per server.",
      "STATE: UP or DOWN.  ACTIVE: connections open now.  TOTAL: connections served.",
      "It answers: which servers are in use right now?"]),
    ("TERMINAL 3", "Health log", "docker logs -f lb 2>&1 | grep health", "WE SEE THE REASON HERE",
     ["The load balancer's own log. A line appears only when a server changes state.",
      "Each line has the exact time, the server, the new state and the reason.",
      "It answers: when and why did a server go UP or DOWN?"]),
]

GLOSSARY = [
    ("Client", "A program that opens a TCP connection and asks for data. Here, our tool bin/loadgen plays many clients."),
    ("Load balancer", "One address (port 8080) for all clients. It passes each connection on to one of the servers."),
    ("Backend", "A server that does the work. We run four: backend-1 to backend-4 (172.30.0.11 to .14)."),
    ("Health check", "Every 500 ms the load balancer sends PING to each backend and expects PONG."),
    ("UP / DOWN", "3 failed checks in a row = DOWN, no new traffic. 2 good checks in a row = UP again."),
]


def build(rec):
    """rec offers find(src, text, part, after), next_status(i), runs, and time(i)."""
    steps = []
    find, runs = rec.find, rec.runs

    def say(anchor, head, body, hl=(), live=False):
        if anchor is not None:
            steps.append(dict(kind="say", at=anchor, head=head, body=body, hl=list(hl), live=live))

    def cmd(anchor, title, command, rows):
        if anchor is not None:
            steps.append(dict(kind="cmd", at=anchor, title=title, command=command, rows=rows))

    def secs(a, b):
        return f"{rec.time(b) - rec.time(a):.1f} s" if a is not None and b is not None else "a moment"

    def counts(run):
        return ", ".join(f"{k} = {v}" for k, v in run["counts"].items())

    # 1 ---------------------------------------------------------------------------------
    say(find("demo", "=== 1.", 1), "Goal: switch on the whole system",
        "We start five containers: four backend servers and one load balancer. "
        "A container is a small isolated machine, so we can crash one without touching the others. "
        "Terminal 2 says \"connection refused\" only because nothing is running yet.", ["dia"])
    cmd(find("demo", "$ docker compose", 1), "Start all five containers", "docker compose --progress quiet -f deploy/docker-compose.yml up -d -t 1", [
        ("docker compose", "manage a group of containers together"),
        ("--progress quiet", "hide the progress messages"),
        ("-f deploy/docker-compose.yml", "the file that describes our 4 backends and the load balancer"),
        ("up -d", "create and start them, in the background"),
        ("-t 1", "wait at most 1 second when an old container must stop"),
    ])
    a = find("log", "state=UP", 1)
    say(rec.next_status(find("demo", "lb  ", 1) or a), "All four backends turned UP",
        "A new backend is not trusted at first: it begins as DOWN. After 2 successful PING/PONG checks "
        "Terminal 3 logs state=UP, and Terminal 2 shows UP. The system is ready for clients.", ["t2", "t3"], live=True)

    # 2 ---------------------------------------------------------------------------------
    say(find("demo", "=== 2.", 2), "Goal: show that traffic is shared equally",
        "Round-robin means taking turns: backend 1, 2, 3, 4, then 1 again. "
        "With 400 requests and 4 backends, each should get exactly 100.", ["dia"])
    cmd(find("demo", "$ bin/loadgen", 2), "Send 400 requests", "bin/loadgen -workload W1 -requests 400 -concurrency 20", [
        ("bin/loadgen", "our load generator: it acts as the clients"),
        ("-workload W1", "small job: the backend waits 50 ms, then replies with 4 KB"),
        ("-requests 400", "send 400 requests in total, each on its own TCP connection"),
        ("-concurrency 20", "20 clients working at the same time"),
    ])
    i = find("demo", "Per-backend", 2)
    if i is not None:
        r = runs[0]
        say(i, "How to read the result (1/2)",
            f"Requests: {r['ok']} of {r['total']} succeeded, {r['failed']} failed.   Throughput: {r['rps']} requests finished per second.   "
            f"Latency: p50 = {r['p50']} ms means half of the requests were faster than this; p99 covers 99% of them.",
            [("t1", "Requests:", 3)])
        say(rec.next_status(i, 2), "How to read the result (2/2): the load was shared",
            f"{counts(r)}. The TOTAL column in Terminal 2 shows the same numbers, "
            "counted separately by the load balancer.", [("t1", "Per-backend", 1), ("col", "TOTAL")], live=True)

    # 3 ---------------------------------------------------------------------------------
    say(find("demo", "=== 3.", 3), "Goal: prove that no data is damaged on the way",
        "Each client sends 10 MiB through the load balancer; the backend sends the same bytes back. "
        "The client compares SHA-256 fingerprints of what it sent and what it received.", ["dia"])
    cmd(find("demo", "$ bin/loadgen", 3), "Send large data and check it", "bin/loadgen -workload W3 -requests 8 -concurrency 2", [
        ("-workload W3", "echo job: send 10 MiB, get the same 10 MiB back, compare SHA-256"),
        ("-requests 8", "8 transfers in total"),
        ("-concurrency 2", "2 clients at the same time"),
    ])
    i = find("demo", "Per-backend", 3)
    if i is not None:
        r = runs[1]
        say(rec.next_status(i), f"{r['ok']} of {r['total']} transfers came back identical",
            "A request counts as ok only if the two fingerprints match, so a single changed byte would show as failed. "
            "BYTES_IN and BYTES_OUT in Terminal 2 jumped because of this large data.",
            [("t1", "Requests:", 1), ("col", "BYTES_IN"), ("col", "BYTES_OUT")], live=True)

    # 4 ---------------------------------------------------------------------------------
    say(find("demo", "=== 4.", 4), "Goal: crash a server while clients are using it",
        "This is the main test. Traffic runs for 9 seconds, and we kill backend-2 in the middle. "
        "The load balancer should notice by itself and use the other three.", ["dia"])
    cmd(find("demo", "$ bin/loadgen", 4), "Keep traffic running in the background", "bin/loadgen -workload W1 -duration 9s -concurrency 4 &", [
        ("-duration 9s", "keep sending for 9 seconds instead of a fixed number of requests"),
        ("-concurrency 4", "4 clients at the same time"),
        ("&", "run in the background, so we can type the next command meanwhile"),
    ])
    k = find("demo", "$ docker kill", 4)
    say(rec.next_status(find("demo", "$ bin/loadgen", 4), 2), "Traffic is flowing to all four backends",
        "Watch TOTAL grow in every row. In a moment we kill backend-2.", ["t2"], live=True)
    cmd(k, "Crash backend-2", "docker kill backend-2", [
        ("docker kill", "stop the container at once, with no clean shutdown, like a power cut"),
        ("backend-2", "the server we crash: 172.30.0.12, second row in Terminal 2"),
    ])
    say(k, "backend-2 is dead, but the load balancer does not know yet",
        "Terminal 2 still says UP. The next health checks will fail: 3 failures in a row are needed, "
        "so that one lost packet does not remove a good server.", [("row", 1)], live=True)
    d = find("log", "state=DOWN", 4)
    if d is not None:
        say(rec.next_status(d), f"Detected: backend-2 is DOWN, {secs(k, d)} after the kill command",
            "Terminal 3 gives the reason: streak=3 (three failed checks) and \"i/o timeout\" (no answer). "
            "Terminal 2 marks the row DOWN, and new clients now go only to backends 1, 3 and 4.",
            [("row", 1), ("t3last", 1)])
        say(rec.next_status(d, 3), "Clients are still being served",
            "TOTAL keeps growing for backends 1, 3 and 4. The backend-2 row has stopped.", [("col", "TOTAL")], live=True)
    i = find("demo", "eof before header", 4) or find("demo", "Per-backend", 4)
    if i is not None:
        r = runs[2]
        lost = (f"{r['failed']} failed (\"eof before header\"): the connection closed before any reply came, "
                "because it was already on backend-2 when that died. " if r["failed"] else "None failed. ")
        slow = (f"p99 is about 1 s: some clients waited out the 1 s connect timeout, "
                "then the load balancer retried them on another backend." if float(r["p99"]) > 900 else "")
        say(i, f"Result: {r['ok']} of {r['total']} requests succeeded during the crash", lost + slow,
            [("t1", "Requests:", 1), ("t1", "Latency", 1)] + ([("t1", "Errors:", 2)] if r["failed"] else []), live=True)

    # 5 ---------------------------------------------------------------------------------
    say(find("demo", "=== 5.", 5), "Goal: bring the crashed server back",
        "Nobody tells the load balancer that backend-2 has returned. The health checks must find out.", ["dia"], live=True)
    k = find("demo", "$ docker start", 5)
    cmd(k, "Start backend-2 again", "docker start backend-2", [
        ("docker start", "start a container that was stopped or killed"),
        ("backend-2", "the server we crashed in part 4"),
    ])
    d = find("log", "state=UP", 5)
    if d is not None:
        say(rec.next_status(d), f"backend-2 is UP again, {secs(k, d)} after the start command",
            "Two PING/PONG checks in a row succeeded (streak=2), so the load balancer trusts it again. "
            "Next we send 80 requests to see if it really gets traffic.", [("row", 1), ("t3last", 1)], live=True)
    i = find("demo", "Per-backend", 5)
    if i is not None:
        say(i, "backend-2 is back in the rotation", f"{counts(runs[3])}. The load balancer was not restarted or changed.",
            [("t1", "Per-backend", 1)], live=True)

    # 6 ---------------------------------------------------------------------------------
    say(find("demo", "=== 6.", 6), "Goal: catch a server that is frozen, not dead",
        "A frozen program still looks alive: its operating system keeps accepting TCP connections, "
        "but the program never answers. A simple \"can I connect?\" check would miss this.", ["dia"])
    k = find("demo", "$ docker pause", 6)
    cmd(k, "Freeze backend-3", "docker pause backend-3", [
        ("docker pause", "freeze the program inside the container; it is not stopped, it just hangs"),
        ("backend-3", "the server we freeze: 172.30.0.13, third row in Terminal 2"),
    ])
    d = find("log", "state=DOWN", 6)
    if d is not None:
        say(rec.next_status(d), f"The frozen server is caught, {secs(k, d)} after the pause command",
            "Compare the reason in Terminal 3. After the crash it was \"dial ... timeout\": could not connect. "
            "Now it is \"read ... timeout\": connected and sent PING, but no PONG came back.",
            [("row", 2), ("t3last", 1)])
    k = find("demo", "$ docker unpause", 6)
    say(k, "docker unpause backend-3: let the program continue",
        "It can answer PING again, so after 2 good checks it should return to UP.", [("t1", "$ docker unpause", 1)], live=True)
    d = find("log", "state=UP", 6)
    if d is not None:
        say(rec.next_status(d), "backend-3 is UP again",
            f"Recovery took {secs(k, d)}. All four backends are healthy.", [("row", 2), ("t3last", 1)], live=True)

    # 7 ---------------------------------------------------------------------------------
    say(find("demo", "=== 7.", 7), "Goal: see what happens when every server is down",
        "We kill all four backends with one command. No backend can serve a client now, "
        "so the right behaviour is to refuse quickly and not leave clients waiting.", ["dia"])
    d = find("log", "state=DOWN", 7)
    say(rec.next_status(d), "All four backends are DOWN",
        "The load balancer itself is still running: Terminal 2 still gets its answers. "
        "Now we send 5 requests, one after another.", ["t2", "dia"], live=True)
    i = find("demo", "eof before header", 7)
    if i is not None:
        r = runs[4]
        say(i, f"{r['failed']} of {r['total']} requests failed, as they should",
            f"The important number is elapsed = {r['elapsed']} s. Each connection was closed at once, so "
            "no client was left waiting. This is called \"fail closed\".", [("t1", "Requests:", 1)])
    k = find("demo", "$ docker start", 7)
    say(k, "docker start backend-1: bring back only one server",
        "The other three stay down. One healthy backend should be enough to serve clients again.",
        [("t1", "$ docker start", 1)], live=True)
    i = find("demo", "Per-backend", 7, nth=1)
    if i is not None:
        r = runs[5]
        say(rec.next_status(i), "Service is back with a single server",
            f"{r['ok']} of {r['total']} requests succeeded, all on backend-1. The load balancer was never restarted.",
            [("t1", "Requests:", 1), ("t1", "Per-backend", 1), "t2"], live=True)

    # 8 ---------------------------------------------------------------------------------
    say(find("demo", "=== 8.", 8), "Goal: compare two ways of choosing a server",
        "Round-robin takes turns and ignores how busy a server is. Least-connections picks the server with the "
        "fewest open connections. We make backend-4 slow and give both the same load.", ["dia"])
    cmd(find("demo", "$ B4_EXTRA_DELAY=200ms docker", 8), "Restart with a slow backend-4", "B4_EXTRA_DELAY=200ms docker compose ... up -d -t 1", [
        ("B4_EXTRA_DELAY=200ms", "a setting read by our compose file: backend-4 answers 200 ms later than the others"),
        ("docker compose ... up -d", "same start command as in part 1; it applies the new setting"),
    ])
    cmd(find("demo", "-mode RR", 8), "Test A: round-robin", "bin/loadgen -workload W1 -requests 400 -concurrency 20 -mode RR", [
        ("-requests 400 -concurrency 20", "same load as in part 2"),
        ("-mode RR", "only a label printed in the result (RR = round-robin)"),
    ])
    busy = rec.busy_status(8, 3)
    if busy is not None:
        i, n = busy
        say(i, "Connections pile up on the slow server",
            f"Look at ACTIVE: backend-4 has {n} open connections, the others only a few. "
            "Round-robin keeps giving it every fourth client although it is behind.", [("col", "ACTIVE")])
    i = find("demo", "Per-backend", 8)
    if i is not None:
        r = runs[6]
        say(i, f"Round-robin: finished in {r['elapsed']} s",
            f"{counts(r)}. The slow server got the same share as the fast ones, so many clients had to wait for it.",
            [("t1", "Requests:", 1), ("t1", "Per-backend", 1)], live=True)
    cmd(find("demo", "LB_CONFIG=", 8), "Switch to least-connections", "B4_EXTRA_DELAY=200ms LB_CONFIG=/etc/lb/lb.lc.yaml docker compose ... up -d -t 1", [
        ("B4_EXTRA_DELAY=200ms", "backend-4 stays slow"),
        ("LB_CONFIG=/etc/lb/lb.lc.yaml", "start the load balancer with another config file: algorithm = least_conn"),
        ("docker compose ... up -d", "recreates the load balancer, so its counters start again from 0"),
    ])
    say(rec.next_status(find("demo", "-mode LC", 8)), "Test B: the same 400 requests with least-connections",
        "The first line in Terminal 2 now says Algorithm: least_conn. -mode LC is again only a label. "
        "ACTIVE now stays balanced: no pile-up on backend-4.",
        [("col", "ACTIVE"), ("t1", "-mode LC", 1)])
    i = find("demo", "Per-backend", 8, nth=1)
    if i is not None:
        a, b = runs[6], runs[7]
        slow = b["counts"].get("backend-4", 0)
        say(i, f"Least-connections: finished in {b['elapsed']} s instead of {a['elapsed']} s",
            f"backend-4 got only {slow} requests instead of {a['counts'].get('backend-4', 0)}, and throughput went from {a['rps']} to {b['rps']} "
            f"requests per second. p95 stays near {float(b['p95']):.0f} ms, because {100 * slow / b['total']:.0f}% of requests still meet the slow server.",
            [("t1", "Requests:", 1), ("t1", "Per-backend", 1)], live=True)
    return steps


def summary(rec):
    r = rec.runs
    down4 = rec.time(rec.find("log", "state=DOWN", 4)) - rec.time(rec.find("demo", "$ docker kill", 4))
    down6 = rec.time(rec.find("log", "state=DOWN", 6)) - rec.time(rec.find("demo", "$ docker pause", 6))
    return [
        ("Equal sharing", f"{r[0]['ok']} of {r[0]['total']} requests ok, split " + " / ".join(map(str, r[0]["counts"].values()))),
        ("Data integrity", f"{r[1]['ok']} of {r[1]['total']} transfers of 10 MiB came back identical (SHA-256)"),
        ("Crash under load", f"detected in {down4:.1f} s; {r[2]['ok']} of {r[2]['total']} requests still succeeded"),
        ("Recovery", "the restarted server got traffic again without manual work"),
        ("Frozen server", f"detected in {down6:.1f} s, because PING got no PONG"),
        ("All servers down", "clients refused at once; service resumed with the first server back"),
        ("One slow server", f"round-robin {r[6]['elapsed']} s, least-connections {r[7]['elapsed']} s for the same load"),
    ]
