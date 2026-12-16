# Experiment Summary Tables

## Performance Matrix (Mean of 3 Repeats)

| mode | workload | runs | total_requests | ok_requests | success_rate_pct | rps_mean | rps_std | mib_s_mean | p50_ms_mean | p50_ms_std | p95_ms_mean | p95_ms_std | p99_ms_mean | p99_ms_std | ttfb_p50_ms | connect_p50_ms |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| D0 | W1 | 3 | 1200 | 1200 | 100.0 | 312.673 | 0.413 | 1.228 | 51.08 | 0.023 | 51.747 | 0.234 | 52.041 | 0.358 | 51.024 | 0.101 |
| P1 | W1 | 3 | 1200 | 1200 | 100.0 | 308.543 | 2.415 | 1.212 | 51.634 | 0.352 | 53.121 | 0.743 | 54.267 | 1.266 | 51.562 | 0.134 |
| RR | W1 | 3 | 1200 | 1200 | 100.0 | 311.121 | 0.754 | 1.222 | 51.185 | 0.141 | 52.802 | 0.559 | 53.69 | 0.575 | 51.128 | 0.112 |
| LC | W1 | 3 | 1200 | 1200 | 100.0 | 310.206 | 0.505 | 1.218 | 51.408 | 0.092 | 52.583 | 0.149 | 53.157 | 0.337 | 51.334 | 0.108 |
| RR | W2 | 3 | 360 | 360 | 100.0 | 17.319 | 0.009 | 0.068 | 51.998 | 0.613 | 3839.226 | 0.155 | 4887.459 | 0.1 | 51.955 | 0.167 |
| LC | W2 | 3 | 360 | 360 | 100.0 | 17.328 | 0.003 | 0.068 | 51.458 | 0.201 | 3839.738 | 0.212 | 4887.128 | 0.212 | 51.366 | 0.138 |
| D0 | W3 | 3 | 24 | 24 | 100.0 | 117.161 | 14.916 | 2343.221 | 16.839 | 2.032 | 19.398 | 3.091 | 19.718 | 3.268 | 0.728 | 0.205 |
| P1 | W3 | 3 | 24 | 24 | 100.0 | 108.435 | 17.858 | 2168.709 | 18.03 | 4.286 | 21.453 | 3.851 | 22.231 | 3.971 | 1.319 | 0.221 |


## Failure Injection Scenarios

| scenario | probe_mode | detection_time_ms | recovery_time_ms | total_requests | ok_requests | failed_requests | max_latency_ms | note |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| S1 | app | 1628.0 | 670.0 | 963 | 962 | 1 | 1052.1 |  |
| S2 | app | 1623.0 | 683.0 | 1014 | 1014 | 0 | 6421.3 | connect_timeout retry bridged detection window |
| S3a | app | 1628.0 | 288.0 | 795 | 795 | 0 | 6039.1 |  |
| S3b | tcp_connect |  |  | 651 | 646 | 5 | 4003.2 | control: backend stayed UP; paused traffic timed out |
| S3c | app (idle=10s) | 1569.0 | 574.0 | 40 | 40 | 0 | 9993.0 | active_while_down=2, idle_close=9.992s/9.993s, drain_ok=True |
| S4 | app | 1600.0 | 1468.0 | 95014 | 680 | 94334 | 2001.5 | all 4 DOWN -> immediate fail-closed |


## File Descriptor Leak Check

| timestamp_utc | phase | open_fds | active_connections | healthy_backends |
| --- | --- | --- | --- | --- |
| 2026-12-16T09:05:22.476Z | before_load | 8 | 0 | 4 |
| 2026-12-16T09:05:23.114Z | during_load | 58 | 28 | 4 |
| 2026-12-16T09:05:29.644Z | after_idle | 8 | 0 | 4 |
