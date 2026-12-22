# Experiment Summary Tables

## Performance Matrix (Mean of 5 Repeats)

| mode | workload | runs | total_requests | ok_requests | success_rate_pct | rps_mean | rps_std | mib_s_mean | p50_ms_mean | p50_ms_std | p95_ms_mean | p95_ms_std | p99_ms_mean | p99_ms_std | ttfb_p50_ms | connect_p50_ms |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| D0 | W1 | 5 | 2000 | 2000 | 100.0 | 304.912 | 3.634 | 1.197 | 52.051 | 0.573 | 53.998 | 0.792 | 54.8 | 0.893 | 51.811 | 0.4 |
| P1 | W1 | 5 | 2000 | 2000 | 100.0 | 296.337 | 2.121 | 1.164 | 53.386 | 0.413 | 56.214 | 0.975 | 59.886 | 4.121 | 53.182 | 0.52 |
| RR | W1 | 5 | 2000 | 2000 | 100.0 | 296.345 | 1.553 | 1.164 | 53.201 | 0.254 | 56.822 | 0.692 | 58.797 | 1.75 | 52.936 | 0.487 |
| LC | W1 | 5 | 2000 | 2000 | 100.0 | 297.153 | 1.544 | 1.167 | 53.154 | 0.251 | 56.22 | 0.661 | 57.816 | 0.697 | 52.937 | 0.509 |
| RR | W2 | 5 | 600 | 600 | 100.0 | 17.301 | 0.006 | 0.068 | 53.782 | 0.486 | 3841.653 | 0.466 | 4888.246 | 0.839 | 53.587 | 0.537 |
| LC | W2 | 5 | 600 | 600 | 100.0 | 17.3 | 0.006 | 0.068 | 53.656 | 0.234 | 3841.314 | 0.564 | 4889.215 | 1.189 | 53.432 | 0.492 |
| D0 | W3 | 5 | 40 | 40 | 100.0 | 162.596 | 13.246 | 3251.92 | 11.857 | 1.364 | 14.169 | 1.028 | 14.562 | 1.165 | 0.372 | 0.114 |
| P1 | W3 | 5 | 40 | 40 | 100.0 | 110.728 | 11.722 | 2214.56 | 17.248 | 1.753 | 22.297 | 3.853 | 22.816 | 3.872 | 0.885 | 0.18 |


## Per-Backend Distribution (Coefficient of Variation of Request Counts)

| mode | workload | count_cv_pct |
| --- | --- | --- |
| D0 | W1 | 0.0 |
| D0 | W3 | 0.0 |
| LC | W1 | 0.37 |
| LC | W2 | 15.51 |
| P1 | W1 | 0.0 |
| P1 | W3 | 0.0 |
| RR | W1 | 0.0 |
| RR | W2 | 0.0 |


## Failure Injection Scenarios (Single RR Run; Means over Repeats in experiments_extra.md)

| scenario | probe_mode | detection_time_ms | recovery_time_ms | total_requests | ok_requests | failed_requests | max_latency_ms | served_by_down_backend | note |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| S1 | app | 903.0 | 873.0 | 955 | 954 | 1 | 1053.9 | 0.0 |  |
| S2 | app | 1581.0 | 999.0 | 1004 | 1004 | 0 | 6429.2 | 0.0 | connect_timeout retry bridged detection window |
| S3a | app | 1621.0 | 727.0 | 763 | 763 | 0 | 6168.5 | 0.0 |  |
| S3b | tcp_connect |  |  | 632 | 626 | 6 | 4004.1 |  | control: backend stayed UP; paused traffic timed out |
| S3c | app (idle=10s) | 1541.0 | 546.0 | 40 | 40 | 0 | 9993.0 |  | active_while_down=2, idle_close=9.991s/9.993s, drain_ok=True |
| S4 | app | 1616.0 | 839.0 | 156829 | 664 | 156165 | 2002.2 | 0.0 | all 4 DOWN -> immediate fail-closed; backend-1 restarted alone |


## File Descriptor Leak Check

| timestamp_utc | phase | open_fds | active_connections | healthy_backends |
| --- | --- | --- | --- | --- |
| 2026-12-20T04:23:14.280Z | before_load | 8 | 0 | 4 |
| 2026-12-20T04:23:14.909Z | during_load | 64 | 28 | 4 |
| 2026-12-20T04:23:21.440Z | after_idle | 8 | 0 | 4 |
