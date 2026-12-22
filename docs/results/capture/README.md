# Packet Capture: Annotated (Figure E)

Captured with `scripts/run_capture.sh` on the Compose bridge (`br-…` for network `172.30.0.0/24`) using `dumpcap`. The filter is `(arp or (tcp and net 172.30.0.0/24)) and not port 9090`.

- `lb_demo.pcapng`: the capture (875 packets). Open it in Wireshark.
- `lb_demo.txt`: the same packets as `tcpdump -nn -tttt` text.
- `capture_events.log`: when each step started (UTC; generated locally by `scripts/run_capture.sh`, ignored via `*.log`).
- `capture_lb.log`: LB log for the same run, with the health state changes (generated locally by `scripts/run_capture.sh`, ignored via `*.log`).

Packet times below are local time (UTC+5) as tcpdump prints them. Event and LB log times are UTC. Addresses: LB `172.30.0.10`, backends `172.30.0.11`–`.14`, load generator container `172.30.0.2`. TCP options are trimmed for readability.

## 1. Application-level health probe (`PING` / `PONG`)

The LB opens a new TCP connection every 500 ms per backend, sends `PING\n` (5 bytes), reads `PONG backend-1\n` (15 bytes), and closes.

```
08:51:48.962472 172.30.0.10.52628 > 172.30.0.11.8091: [S]                    probe SYN
08:51:48.962533 172.30.0.11.8091 > 172.30.0.10.52628: [S.]                   SYN-ACK
08:51:48.962567 172.30.0.10.52628 > 172.30.0.11.8091: [.]  ack 1             handshake done
08:51:48.962780 172.30.0.10.52628 > 172.30.0.11.8091: [P.] seq 1:6, len 5    "PING\n"
08:51:48.963037 172.30.0.11.8091 > 172.30.0.10.52628: [P.] seq 1:16, len 15  "PONG backend-1\n"
08:51:48.963140 172.30.0.10.52628 > 172.30.0.11.8091: [F.]                   LB closes the probe
08:51:48.963155 172.30.0.11.8091 > 172.30.0.10.52628: [F.]                   backend closes
```

## 2. One request = two separate TCP connections

The client's handshake completes with the LB. Only then does the LB dial the backend from its own ephemeral port (`43802`). The bytes are copied between the two connections.

```
08:51:52.228813 172.30.0.2.57412 > 172.30.0.10.8080: [S]                     client -> LB handshake
08:51:52.228835 172.30.0.10.8080 > 172.30.0.2.57412: [S.]
08:51:52.228849 172.30.0.2.57412 > 172.30.0.10.8080: [.]
08:51:52.228952 172.30.0.2.57412 > 172.30.0.10.8080: [P.] len 12             "REQ 50 1024\n"
08:51:52.228985 172.30.0.2.57412 > 172.30.0.10.8080: [F.]                    client half-closes
08:51:52.229022 172.30.0.10.43802 > 172.30.0.11.8091: [S]                    LB -> backend: NEW connection
08:51:52.229040 172.30.0.11.8091 > 172.30.0.10.43802: [S.]
08:51:52.229051 172.30.0.10.43802 > 172.30.0.11.8091: [.]
08:51:52.229154 172.30.0.10.43802 > 172.30.0.11.8091: [P.] len 12            request relayed
08:51:52.229173 172.30.0.10.43802 > 172.30.0.11.8091: [F.]                   client's FIN relayed (CloseWrite)
08:51:52.279388 172.30.0.11.8091 > 172.30.0.10.43802: [P.] len 10            "backend-1\n" after the 50 ms service time
08:51:52.279450 172.30.0.11.8091 > 172.30.0.10.43802: [P.] len 1024          payload
08:51:52.279468 172.30.0.10.8080 > 172.30.0.2.57412: [P.] len 10             relayed to client
08:51:52.279505 172.30.0.10.8080 > 172.30.0.2.57412: [P.] len 1024
08:51:52.279534 172.30.0.11.8091 > 172.30.0.10.43802: [F.]                   backend done
08:51:52.279588 172.30.0.10.8080 > 172.30.0.2.57412: [F.]                    FIN relayed to client
```

From the client SYN to the LB's SYN to the backend takes 0.21 ms. The LB adds about 0.02–0.08 ms per relayed segment.

## 3. Half-close: data keeps flowing after the client's FIN

The client sends `ECHO\n` plus 2048 bytes, then `FIN`. The LB passes the FIN to the backend as a write-side shutdown. The backend still sends the 2048-byte echo back afterwards, which proves only one direction was closed.

```
08:51:53.266392 172.30.0.2.57422 > 172.30.0.10.8080: [P.] len 2053           "ECHO\n" + 2048 B
08:51:53.266430 172.30.0.2.57422 > 172.30.0.10.8080: [F.] seq 2054           client FIN (write side only)
08:51:53.266598 172.30.0.10.54154 > 172.30.0.12.8092: [P.] len 2053          relayed
08:51:53.266634 172.30.0.10.54154 > 172.30.0.12.8092: [F.] seq 2054          FIN relayed with CloseWrite
08:51:53.266669 172.30.0.12.8092 > 172.30.0.10.54154: [P.] len 2048          echo still flows AFTER the FIN
08:51:53.266700 172.30.0.10.8080 > 172.30.0.2.57422: [P.] len 2048           relayed to client
08:51:53.266761 172.30.0.12.8092 > 172.30.0.10.54154: [F.]                   backend finishes
08:51:53.266798 172.30.0.10.8080 > 172.30.0.2.57422: [F.]                    FIN relayed to client
```

## 4. Backend killed: two failure signatures in one trace

`docker kill backend-2` ran at 03:51:53.896 UTC (08:51:53.896 local).

```
08:51:53.962787 172.30.0.10.54162 > 172.30.0.12.8092: [S]                    probe 1 after kill
08:51:53.962815 172.30.0.12.8092 > 172.30.0.10.54162: [R.]                   RST: connection refused (process gone, namespace still up)
08:51:54.462487 172.30.0.10.54174 > 172.30.0.12.8092: [S]                    probe 2: no answer at all
08:51:54.962721 172.30.0.10.54180 > 172.30.0.12.8092: [S]                    probe 3: no answer (container's IP is gone)
```

The LB log marks it `DOWN` at 03:51:55.263 UTC, after `fall=3` failed probes, with reason `dial tcp4 172.30.0.12:8092: i/o timeout`. Detection took 1.37 s. The kill first looks like a crash (RST) and then like an unreachable host (timeout), the first two failure signatures from Submission 1, Section 2.1.

## 5. All backends down: fail closed with RST

The other three backends were killed and marked `DOWN` at 03:51:58.263 UTC. Then one more request was sent:

```
08:51:59.608942 172.30.0.2.57428 > 172.30.0.10.8080: [S]                     the LB still accepts the TCP connection...
08:51:59.608967 172.30.0.10.8080 > 172.30.0.2.57428: [S.]
08:51:59.608985 172.30.0.2.57428 > 172.30.0.10.8080: [.]
08:51:59.609075 172.30.0.2.57428 > 172.30.0.10.8080: [P.] len 12             "REQ 50 4096\n"
08:51:59.609101 172.30.0.2.57428 > 172.30.0.10.8080: [F.]
08:51:59.609139 172.30.0.10.8080 > 172.30.0.2.57428: [R.]                    ...then resets it 0.2 ms later: fail closed
```

No SYN goes to any backend. The LB closes the client socket with the request still unread, so the kernel sends RST instead of FIN. The load generator reports `connection reset by peer`.

## 6. Recovery

After `docker start`, backend-1 is `UP` at 03:52:00.962 and the others by 03:52:01.962 UTC, each after `rise=2` successful probes.
