# LCS server: a guide for Claude

LCS (Local Comic Server) is a comic library server in Go with SQLite. People run it in
Docker, or inside LCS, the Mac app, which starts this program as its helper. The readers
are SpinRack (iPad and iPhone), KOReader and other OPDS apps. It was called Gutter Server:
the module, the image, `GUTTER_*` and `gutter.db` keep that name on purpose.

The two apps are in another repo (rthaines211/spinrack, Flutter). What they ask of this
server is a contract: versions that people have installed go on asking it.

## Run it

Needs Go (the version is in `go.mod`) and a C compiler. A library of three comics, away
from any real one:

```sh
D=$(mktemp -d); mkdir -p "$D/comics/Saga"
cp server/testdata/test.cbz "$D/comics/Saga/Saga 001.cbz"
cp archive/testdata/rar5.cbr "$D/comics/Saga/Saga 002.cbr"
cp archive/testdata/epub/calibre.epub "$D/comics/Saga/Saga 003.epub"
printf 'port: 18081\ncomic_dirs: ["%s/comics"]\ndb_path: "%s/gutter.db"\n' "$D" "$D" > "$D/config.yaml"
go build -o "$D/lcs" . && GUTTER_PASSWORD=test "$D/lcs" -config "$D/config.yaml"
```

Then `curl -u x:test http://127.0.0.1:18081/library`; `/` is the status page, `/_admin/`
the console and `/_admin/endpoints` every route. Never use port 8081 or a folder of real
comics: someone's own LCS may run there.

## Test it

| What | Command |
|---|---|
| One thing, while you work | `go test ./server -run 'Storage'` |
| Everything (3 to 5 minutes) | `go vet ./... && go test ./...` |
| The whole program on an awkward library | `go test ./internal/wholeserver` |
| A finished program | `scripts/check-server.sh <program>` |
| A Docker image | `scripts/check-docker.sh <image> [<older image>]` |
| Two parts using the same memory | the `race` job in `.github/workflows/ci.yml`, by hand |
| Today's app against it | `tools/real_server_tests.sh` in rthaines211/spinrack, or the `the-app` job |
| Hours of reading, or a month in 50 minutes | `docs/LONG-RUNS.md` |
| SpinRack 1.2's own code against it | `scripts/spinrack/run.sh`, see `docs/SPINRACK.md` |

- Test comics are in `archive/testdata` and `server/testdata`; how the RARs were made is
  at the top of the tests that use them. Never commit a real comic.
- `newTestServer`, `addComic`, `mustScan`, `fillRows` and `dumpRows` in `server/*_test.go`
  make a library, scan it, and compare all of it before and after.
- Something odd about a file or a folder is broken? Add a line to the list in
  `internal/wholeserver/awkward_test.go`.
- `gofmt` only the files you changed: a few old ones aren't formatted.

## Where things are

| Folder | What it does |
|---|---|
| `main.go` | Flags, start, and the wiring of all below. |
| `server/` | Routes, scan, covers, pages, sync. `router.go` lists the routes. |
| `server/admin/` | The console and `/admin/*`; scan state and schedule. |
| `store/` | The library: tables, migrations, backups, notices. |
| `archive/` | Opens CBZ, CBR, CB7, CBT, PDF and ePUB, and decodes pages. |
| `metadata/`, `match/`, `enrichment/`, `comicvine/`, `metron/` | Details from files and from online. |
| `writeback/`, `moves/`, `rename/`, `organize/` | All that changes files on disk. |
| `opds/`, `kosync/`, `mcpserver/` | Catalogs, KOReader's places, Claude. |
| `internal/system/` | What Mac, Linux and Windows each do their own way: disk space, disks, locks. |
| `docs/` | For people who run it. `docs/CONFIG.md` has every setting. |

## Never change

1. **The ids.** A comic's id is its path in the library, encoded (`store.PathToID`); a
   series' comes from its folder. Reading places, downloads and other apps' links hang on
   them. When a file moves, its rows move with it (`moves/`).
2. **Someone's comics.** Nothing is written into a comic unless they turned that on, and
   nothing is ever deleted. A scan never forgets the series of a folder it can't read.
3. **How a publisher is spelled** in what is stored or sent: SpinRack locks series by it.
4. **What an older app gets.** Add fields; don't rename, remove or give another meaning.
   SpinRack 1.2 and later must go on working.
5. **Page numbers** without a migration: they start at 0, and places are saved by them
   (`server/page_order_migration.go`).
6. **Names people have in their setup**: `GUTTER_*`, `/data`, `gutter.db`, the image's name.

## Traps

- **A change to the tables**: raise `libraryFormat` in `store/format.go` once per release;
  a test says when. A new table about comics goes in `comicIDTables` (`store/migrate.go`),
  or renaming a comic fails.
- **A new route** goes in `router.go`, in `routes.go`, and in `guestReads` (`guest.go`) or
  `ownersOnly` (`guest_test.go`). Tests fail until it is in all of them.
- **Transactions** take the write lock at once. Don't write through `s.db` while a `tx` is
  open: it waits 5 seconds and fails with "database is locked".
- **A drive that went away doesn't fail, it hangs.** Ask it with a time limit
  (`server/drives.go`), never while holding a lock.
- **Background work on comics** gives way to readers and scans (`giveWay`, `pace` in
  `server/give_way.go`), waits in the quiet hours (`s.quiet()`), and starts with
  `defer caught(…)` so that one bad file can't end the server.
- **Decode a page** only inside `archive.WithPicture`, which keeps memory in bounds. Never
  one inside another, and no `PageAt` in it.
- **It has to build for Windows** (the `windows` job, `docs/WINDOWS.md`). A system call goes
  in `internal/system`, and a path that is stored or sent has "/": `filepath.ToSlash`.
- **A file can be hostile or cut off.** Sizes it names are checked before memory is set
  aside.
- **`stopped because: `** starts the last line of a server that can't go on, and the Mac
  app shows what follows. Give a new failure its sentence in `stopreason.go`.
- **On a Mac** the helper gets its folders with `-bookmark` and `-offline`, and `LCS_APP=1`
  closes the console. `git archive` builds it, so only committed files count.
- **Limits in tests** are package variables: put them back, and wait for work in the
  background first, or the `race` job fails.

## Changes

- Branch from `roadmap-next` and open the pull request into it. `main` is what is public,
  and only its owner decides what goes there. A `v*` tag publishes the Docker image.
- Fix it with a test that failed before. Add a line under "Unreleased" in `CHANGELOG.md`,
  in words for someone who reads comics, and the setting or route to `docs/CONFIG.md`.
- What people read (messages, docs, the console) is short and plain: what is wrong, then
  what to do. No blame, no jargon.
- At a release: `docs/GOING-BACK.md` and the top of `internal/wholeserver/updates_test.go`.
