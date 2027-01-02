# LCS: Local Comic Server

**Your comics, your server, every screen you read on.** LCS is a free,
open-source comic server you run yourself. Point it at your comics folder and
read on iPad and iPhone with SpinRack, or in any OPDS reader.

<p>
  <a href="https://apps.apple.com/us/app/spinrack-comic-reader/id6831270255"><img alt="Get SpinRack for iPad and iPhone on the App Store" src="https://img.shields.io/badge/SpinRack-iPad%20%26%20iPhone-0A84FF?logo=apple&logoColor=white&style=for-the-badge"></a>
  <a href="LICENSE"><img alt="License: AGPL-3.0" src="https://img.shields.io/badge/license-AGPL--3.0-2E7D32?style=for-the-badge"></a>
</p>

![LCS on a Mac: shelves of comics, then one opens and its pages turn](docs/images/lcs-moving.gif)

*LCS on a Mac. Its shelves, a series, and a comic in two pages.*

![SpinRack on an iPad: the comic you are reading fills one half, and the next ones wait below](docs/images/spinrack-ipad.png)

*SpinRack on an iPad, with the same comics. It opens where you stopped.*

<sub>The comics in these pictures are made up.</sub>

A self-hosted comic library server (Go + SQLite) for the
[SpinRack](https://github.com/rthaines211/gutter) iPad/iPhone reader. It was
called Gutter Server until December 2026; the repository, the Docker image
(`ghcr.io/rthaines211/gutter-server`), the Homebrew formula, the binary and
the `GUTTER_*` settings keep that name, so existing installs need no changes.
It scans a
comics folder laid out as one folder per series, CBZ, CBR, CB7, CBT, ZIP, RAR, PDF or comic ePUB files inside
(`<comics>/<Series>/*.cbz`), serves pages and covers, and syncs reading
progress. Libraries laid out for Komga or Kavita work as they are; see
[How folders become series](#how-folders-become-series).

LCS is also an app for the Mac, with this server inside and nothing to set up:
its code is in [rthaines211/spinrack](https://github.com/rthaines211/spinrack)
(`macos/`), and problems with it are welcome [there](https://github.com/rthaines211/spinrack/issues).
It needs a Mac with Apple silicon; for an older Mac there is [the server by itself](docs/INTEL-MAC.md).

## How folders become series

Every folder with comics in it is a series, at any depth. The exception is
Kavita's layout, where one series fills several folders:

```
Naruto/
  Volume 1/          also v01, Vol. 1, Season 1, Book 1, Band 1, Bd. 1,
                     Tome 1, T01, Tomo 1, Libro 1, "Naruto v01"
  Volume 2/
  Chapter 12/        also Ch. 12, c012, Chapitre 12, Kapitel 12
  Specials/          also Extras, Omake, Artbooks
  Naruto Ch 700.cbz
```

That is one series, "Naruto": volumes in order, then loose chapters, then
specials. A folder with a year in its name (`Batman/Batman Vol. 2 (2011)`) is
a run of its own and stays a separate series. So does a folder you matched to
another book than the rest, or gave a name of your own. LCS never moves or
renames files to do this.

A folder whose name says nothing about the series takes the name of the folder
above it:

- `Batman/Issues`, `Singles`, `Digital`, `Scans` or `CBZ` with Batman comics in
  it is part of "Batman". With other comics in it (`DC/Digital`), it stays a
  series of its own, or several.
- `Batman/TPB`, `HC` or `Omnibus` is a series of its own, "Batman (TPB)", and
  its comics are matched as collected editions.
- `Batman/2016` is "Batman (2016)".

A folder keeps its own name when its comics have that name too
(`Marvel/1985/1985 001.cbz`), when it lies in the comics folder itself, or when
you typed one.

Comics that lie loose in the comics folder itself are grouped by their names:
`Batman 001 (2016).cbz` and `Batman 002 (2017).cbz` are the series "Batman".
When a folder of that name is beside them, they show in its series. A file
whose name has only a number goes to a series named after the comics folder.
A loose series has no folder to rename, so renaming and organizing it isn't
supported.

A folder that mixes series (`Downloads`) is grouped the same way, also by the
series in each file's ComicInfo.xml. That happens when it holds numbered comics
of two titles or more and none of them is named like the folder. To keep such a
folder as one series, put a year in its name (`Crossover (2016)`), or number the
files in reading order (`01 - Avengers 25.cbz`). One you matched or edited
stays one series too.

Downloads that come as one folder per issue (`Saga 001 (2012)`,
`Saga 002 (2012)`) are one series, "Saga". Numbers without zeros or a `#` need
three such folders, as `Fables 1` and `Fables 2` can be two books. A folder you
matched to another book, or edited, stays a series of its own. Such a series
has no folder of its own, so it can't be renamed or organized.

A series is named after its folder, without what a download adds:
`Saga_(2012)_(Digital)_(Zone-Empire)` shows as "Saga (2012)". The year in the
name is the series' year when the comics don't give one. The number is read
from the file name: 1 in `Wolverine 1 of 4`, 24 in
`Batman 024 Every Epilogue Part 2`, and 2 in `Saga v02`. Numbers such as -1, ½,
1,000,000, 1A and 18.HU are kept whole, and `第01巻` is volume 1. When the comic's
own ComicInfo.xml has another number, that one counts, unless several comics
have the same one there, or it is taken by a comic without such details. What
you typed stays.

These styles of file names are read too:

| File name | Read as |
|---|---|
| `wolverine_002.cbz`, `Iron.Man.002.cbz` | Wolverine 2, Iron Man 2 |
| `Saga.001.2012.Digital.cbz` | Saga 1, from 2012 |
| `Batman 025 2017.cbz`, `Batman 025 2017-06-07.cbz` | Batman 25, from 2017 |
| `Naruto v01 c003.cbz` | Naruto, volume 1, chapter 3 |
| `Asterix 01 - Asterix the Gaul.cbz`, `Asterix T01.cbz` | Asterix 1 |

Comics that were listed before LCS could read their names get their numbers
once, when the new version starts. They stay in the series they are in.

A series can go on in a second comics folder: `Spawn` in one and `Spawn` in the
other are one series when the folder has the same name and place in both. Two
runs that share a folder name but not their years aren't mixed; only the one
that was there first, or has more comics, is listed. Put the year in the
folders' names to have both. Renaming and organizing a series over two comics
folders isn't supported.

Every other series can get a new folder name and new file names from LCS, also in
a publisher's folder (`Marvel/Saga`). The admin console's Organize page puts the
last batch of new names back.

A comics folder inside another one is fine to add. Its comics are listed once,
and series and reading progress stay when you add or remove either folder.

### Annuals

Annuals are shown in their series, after the regular issues, wherever you keep
them: among the issues (`Batman (2016)/Batman Annual 001.cbz`), in a folder
inside (`Batman (2016)/Annuals`), or in a folder beside it, the way Comic Vine
names them (`Batman Annual (2016)`, `Absolute Batman 2025 Annual (2025)`).

A folder beside it goes to the series of that name that was running when the
annual came out, by the dates from matching or in the files' ComicInfo.xml.
When no series or more than one fits, it stays a series of its own. You can
take annuals out of a series, or put them in one, in SpinRack and LCS; a scan
never changes your choice. Only the lists change: on disk, in matching and in
renames the folder is still its own. So LCS counts fewer series than you have
folders; the status page and `/library/refresh/status` (`tucked_annuals`) say
how many folders of annuals are shown inside other series. SpinRack older than 1.3 lists them last,
under their file names.

Specials named after a series do the same: `Giant-Size X-Men (1975)` and
`Amazing Spider-Man King-Size Special`, `Batman 80-Page Giant (1998)`, and
`Superman Special (1983)`.

### One series in two folders

A series that lies in two folders, such as `Saga` and `Saga 31-60`, is two series to LCS.
Join them in LCS for Mac: open one, then choose Join With Another Series. Only what is
shown changes: no file moves, each folder keeps its match, and taking them apart gives back
what was there. Other apps do it with `PUT /library/{id}/joined-to`
(`{"series_id": "..."}`) and undo it with `DELETE`.

### The cover of a series

LCS picks the cover by itself: the picture in the folder, or the first comic's. To choose
another, open a comic's menu in LCS for Mac and pick Use as Series Cover, or send
`PUT /library/{id}/cover` with `{"comic_id": "..."}`. `DELETE` goes back to LCS's own
choice.

### Books, and two series in one folder

With a ComicVine key, a folder of separate books, such as Watchmen beside The
Killing Joke, is looked up book by book. A folder of collected volumes gets the
books' own titles and dates, not those of the single issues.

A folder with two series of one name, such as the Daredevil of 1998 and that of
2011, waits in the Inbox and says why. Give each its own folder, or pick one:
the comics of the other then stay without details, because its number 1 is not
theirs. LCS goes by the years in the file names, or else in the files'
ComicInfo.xml. For a single odd file you can pick the exact issue by hand.

## What LCS does

| | |
|---|---|
| **Serves your library** | Scans one folder per series with CBZ, CBR, CB7, CBT, ZIP, RAR, PDF or comic ePUB files inside, then serves pages and covers to your readers. It rescans every 30 minutes, or whenever you ask. A `cover.jpg` in a series' folder becomes its cover, and Mylar's `series.json` gives its name, year, publisher and description. |
| **Leaves your files alone** | The library is mounted read-only. Writing ComicInfo.xml back into your files is off unless you turn it on. |
| **Knows your comics** | Reads ComicInfo.xml from your files. Looks series up with a free ComicVine API key, or in your own ComicVine dump with Metron and GCD as extras. You decide where it isn't sure. |
| **Keeps your place** | Reading progress syncs between SpinRack and KOReader, in both directions. SpinRack also syncs bookmarks. |
| **Speaks OPDS** | An OPDS 1.2 catalog with search, downloads and OPDS-PSE page streaming. |
| **Has an admin console** | `/_admin/` for folders, scans, metadata matching and logs. Off inside the LCS Mac app, except the list of comics you own twice: the rest is in its window. |
| **Is easy to share** | The status page has an App Store link and a QR code, so anyone you share the server with can get the reader. |
| **Runs light** | One Go binary with SQLite, in one Docker container. Reach it from outside your home with [Tailscale or a reverse proxy](docs/REMOTE-ACCESS.md). |

## Readers that work with LCS

| Reader | Runs on | What you get |
|---|---|---|
| [SpinRack](https://apps.apple.com/us/app/spinrack-comic-reader/id6831270255) | iPad, iPhone | The full library, progress and bookmark sync, collections and metadata editing. Reading and sync are free; Pro is one purchase. |
| [KOReader](https://koreader.rocks) | E-readers, Android and more | Browse, stream or download through OPDS, plus progress sync with SpinRack. |
| [Panels](https://apps.apple.com/app/id1236567663) | iPad, iPhone | Browse, search, stream and download through OPDS. Its maker asks for a subscription or a one-time purchase for that. |
| [KedaReader](https://apps.apple.com/app/id1545372338), [Kasane Reader](https://apps.apple.com/app/id6802585922) | iPad, iPhone | OPDS catalogs. Kasane also streams single pages. |
| Other OPDS 1.2 readers | Anywhere | Browse, search and download. |

What Panels, KedaReader and Kasane do is what their makers say in the App Store (read on
December 31, 2026). Nobody has tried them with LCS yet.

Setup for each is in [OPDS and KOReader sync](docs/OPDS-KOREADER.md).

## Quick start

1. Download [`compose.yaml`](compose.yaml).
2. Edit it: point the comics path (`/path/to/your/comics`) at the folder that
   holds one folder per series, with CBZ, CBR, CB7, CBT, ZIP, RAR, PDF or comic ePUB files inside, and set `GUTTER_PASSWORD`
   (the server refuses to start with the placeholder `change-me`). Set `PUID` and
   `PGID` to your own user: `id` prints both.
3. Start it:

   ```sh
   docker compose up -d
   ```

4. Open `http://<host>:8081` and press **Sign In**: any username, and your password. The
   first scan of an empty library starts on its own, and this page shows its
   progress. The admin console is at `/_admin/`.
5. In SpinRack, add the server address (`http://<host>:8081`) and enter the
   password when asked.

Your library is mounted read-only, so LCS never changes your files.

## Docs

- [Configuration reference](docs/CONFIG.md)
- [LCS in Docker](docs/DOCKER.md): your own user, backups, updates
- [Remote access](docs/REMOTE-ACCESS.md)
- [OPDS and KOReader sync](docs/OPDS-KOREADER.md)
- [For makers of reader apps](docs/READER-APPS.md)
- [Changelog and upgrade notes](CHANGELOG.md)
- [Report a security hole, privately](SECURITY.md)

## License

[GNU AGPL-3.0](LICENSE).
