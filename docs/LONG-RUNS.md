# Long runs

Some faults only show after weeks: memory that is never given back, files left open, a
folder that keeps growing. Three tests in `internal/wholeserver` (`longrun_test.go` and
`household_test.go`) look for them in the real program. They are too long for every change, so run them before a release,
or after changing how comics are opened, cached or scanned. They need Linux.

| Run | Command | Takes |
|---|---|---|
| A month at home | `LCS_MONTH=30 go test ./internal/wholeserver -run TestAMonth -v -timeout 0` | 50 minutes |
| A busy household | `LCS_HOUSE_FOR=10m go test ./internal/wholeserver -run TestABusyHousehold -v -timeout 0` | as long as you say |
| Reading without a pause | `LCS_READ_FOR=3h go test ./internal/wholeserver -run TestReadingWithoutAPause -v -timeout 0` | as long as you say |

`LCS_REPORT=<folder>` keeps the measurements as a CSV file. A shorter try: `LCS_MONTH=6`
takes 10 minutes, `LCS_READ_FOR=3m` three.

The first and the last fail when memory, open files or threads are higher in the last third than in the third
before it. The first third is the server warming up.

## A month at home

The server gets a clock that runs 900 times as fast, so its hourly scans, nightly copies and
clearing up happen as they would in a month. 120 series come from a stand-in for ComicVine.
Three people read each evening, their devices ask all day, and each day one comic comes, one
leaves and one gets another name.

Last run, December 31, 2026, on Linux: 8,040 questions, 720 hourly scans. **Nothing keeps
growing.**

![Memory, open files, library and disk over 30 days: all level, disk levelling off](images/long-run-month.svg)

What takes disk beside the library after 30 days, and why it stops:

| What | MB | Stops because |
|---|---|---|
| Covers | 16 | One small picture for each comic that was looked at. Those of comics that left go. |
| Small pages, for the strip under a page | 5 | There is a limit: 500 MB. The test makes it 5 MB, to see it hold. |
| Copies of the library | 7 | Only the last few are kept. |
| Answers about series | 2 | One for each series. |

The library itself grew from 4.8 to 5.1 MB: what people read is kept for the Stats.

## Reading without a pause

Three devices turn pages as fast as they can, each page checked against the file it came
from, while the library is scanned again and again. There are 60 comics of 24 pages of
1988 by 3056.

Last run, January 1, 2027, on Linux, three hours: 8,541,633 questions and 15,694 scans. Every
page was the right one. **No leak**: memory was 65 MB in the second hour and 64 MB in the
third.

![Memory, open files and disk over 3 hours: all level after the first minutes](images/long-run-reading.svg)

- The most memory at any moment was 591 MB, within the first two minutes, when covers
  and small pages were first made from these large pages. It was given back.
- Covers and small pages were all made in the first ten minutes: 80 MB, then nothing more.

## A busy household

Two made-up iPads turn pages, a third downloads comic after comic, and scans go on all the
time with a new comic for each, from one network drive that takes 10 ms over everything. The
iPads ask what SpinRack asks, five pages ahead. It fails on any error, and when someone waits
longer than 5 seconds.

Last run, January 1, 2027, on Linux, ten minutes: 6,200 questions, 211 scans, 30 new comics,
370 downloads. **No errors.**

| What someone waited for | Half of the time | 99 of 100 | The slowest |
|---|---|---|---|
| The first page of a comic | 35 ms | 252 ms | 252 ms |
| A page turn | nothing | nothing | 1.2 s |
| A page, from asking to having it | 16 ms | 411 ms | 1.9 s |
| A whole comic | 1.3 s | 13 s | 33 s |

`TestPageTurnsOnASlowDrive` measures one reader who asks for one page at a time, as KOReader
does, on a drive that takes 15 ms: 34 ms a page with the next pages got ready, 128 ms without.

## The log

Every question is a line in the log: 12 MB in the month at home. On a Mac, LCS starts a new
log when its server starts and the old one is over 5 MB, and keeps one old one. Docker keeps
all of it unless you set a limit (`max-size`).
