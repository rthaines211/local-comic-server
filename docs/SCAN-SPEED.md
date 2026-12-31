# How fast a scan is

Every change is tried on 10,000 made-up comics in 400 folders, on a pretend
network drive that waits 1 ms before each answer (the `scan-speed` job in
`.github/workflows/ci.yml`). The job's page on GitHub shows what it measured.

Measured on 2026-12-31, on a machine with 4 cores:

| | First scan | Scan with nothing new |
|---|---|---|
| Time | 27 s | 6 s |
| Files opened, per comic | 2.1 | 0 |
| Reads, per comic | 3.3 | 0 |
| Looks at a file, per comic | 2.0 | 0.1 |

A first scan stops reading titles and dates after 15 seconds and leaves the rest
to the background or the next scan. The opened files and reads here are those of
all of it; the time is of the first scan alone.

The limits are in `internal/wholeserver/scanspeed_test.go`. The counts are the
sharp ones: they hardly depend on the machine. The times have room, because
GitHub's machines differ.

To run it yourself, on Linux and as root (it mounts the drive with FUSE):

```
SCAN_SPEED=1 go test ./internal/wholeserver -run ScanSpeed -v
```

This says nothing about how a real share behaves when it is far away, asleep or
busy.
