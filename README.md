# LCS: Local Comic Server

**Read the comics on your own computer on your iPad and iPhone.** LCS is free,
and this server is open source. Point it at your comics folders and read them in SpinRack, a
free app from the App Store, or in any app that reads OPDS. No account, and
nothing is uploaded.

<p>
  <a href="https://github.com/rthaines211/spinrack/releases/latest/download/LCS.dmg"><img alt="Download LCS for Mac" src="https://img.shields.io/badge/Download-LCS%20for%20Mac-0A84FF?logo=apple&logoColor=white&style=for-the-badge"></a>
  <a href="https://apps.apple.com/app/id6831270255?pt=129074378&amp;ct=lcs-github&amp;mt=8"><img alt="Get SpinRack for iPad and iPhone on the App Store" src="https://img.shields.io/badge/SpinRack-iPad%20%26%20iPhone-0A84FF?logo=apple&logoColor=white&style=for-the-badge"></a>
  <a href="LICENSE"><img alt="License: AGPL-3.0" src="https://img.shields.io/badge/license-AGPL--3.0-2E7D32?style=for-the-badge"></a>
</p>

![SpinRack on iPad, showing the comic you are reading](docs/images/spinrack-reading.jpg)

## On a Mac: the free app

1. [Download LCS](https://github.com/rthaines211/spinrack/releases/latest/download/LCS.dmg),
   drag it to Applications and open it.
2. Pick the folders your comics are in.
3. On your iPad, open SpinRack, pick **LCS** and tap **Scan the code in LCS**.

It needs a Mac with Apple silicon (M1 or later) and macOS 13 or later. This
server runs inside it, so there is nothing else to install.
[What it does](https://getspinrack.app/lcs) ·
[Help](https://getspinrack.app/lcs-help) ·
[Source of the Mac app](https://github.com/rthaines211/spinrack)

## On a NAS, a PC or an Intel Mac: Docker

Follow the [quick start](#quick-start). It is one container, and your comics are
mounted read-only.

The Docker version is the same server without the Mac app. It was
called Gutter Server until December 2026; the repository, the Docker image
(`ghcr.io/rthaines211/gutter-server`), the Homebrew formula, the binary and
the `GUTTER_*` settings keep that name, so existing installs need no changes.
It scans a
comics folder laid out as one folder per series, CBZ, CBR, CB7, CBT, ZIP, RAR, PDF or comic ePUB files inside
(`<comics>/<Series>/*.cbz`), serves pages and covers, and syncs reading
progress. Libraries laid out for Komga or Kavita work as they are; see
[How folders become series](#how-folders-become-series).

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
`Batman 024 Every Epilogue Part 2`, and 2 in `Saga v02`. What you typed stays.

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

## What LCS does

| | |
|---|---|
| **Serves your library** | Scans one folder per series with CBZ, CBR, CB7, CBT, ZIP, RAR, PDF or comic ePUB files inside, then serves pages and covers to your readers. It rescans every 30 minutes, or whenever you ask. A `cover.jpg` in a series' folder becomes its cover, and Mylar's `series.json` gives its name, year, publisher and description. |
| **Leaves your files alone** | The library is mounted read-only. Writing ComicInfo.xml back into your files is off unless you turn it on. |
| **Knows your comics** | Reads ComicInfo.xml from your files. Looks series up with a free ComicVine API key, or in your own ComicVine dump with Metron and GCD as extras. You decide where it isn't sure. |
| **Keeps your place** | Reading progress syncs between SpinRack and KOReader, in both directions. SpinRack also syncs bookmarks. |
| **Speaks OPDS** | An OPDS 1.2 catalog with search, downloads and OPDS-PSE page streaming. |
| **Has an admin console** | `/_admin/` for folders, scans, metadata matching and logs. |
| **Is easy to share** | The status page has an App Store link and a QR code, so anyone you share the server with can get the reader. |
| **Runs light** | One Go binary with SQLite, in one Docker container. Reach it from outside your home with [Tailscale or a reverse proxy](docs/REMOTE-ACCESS.md). |

## Readers that work with LCS

| Reader | Runs on | What you get |
|---|---|---|
| [SpinRack](https://apps.apple.com/app/id6831270255?pt=129074378&ct=lcs-github&mt=8) | iPad, iPhone | The full library, progress and bookmark sync, collections and metadata editing. Reading and sync are free; Pro is one purchase. |
| [KOReader](https://koreader.rocks) | E-readers, Android and more | Browse, stream or download through OPDS, plus progress sync with SpinRack. |
| Panels, Chunky | iPad | Browse and stream pages through OPDS. |
| Other OPDS 1.2 readers | Anywhere | Browse, search and download. |

Setup for each is in [OPDS and KOReader sync](docs/OPDS-KOREADER.md).

## Quick start

For Docker. On a Mac, [the app](#on-a-mac-the-free-app) is easier.

1. Download [`compose.yaml`](compose.yaml).
2. Edit it: point the comics path (`/path/to/your/comics`) at the folder that
   holds one folder per series, with CBZ, CBR, CB7, CBT, ZIP, RAR, PDF or comic ePUB files inside, and set `GUTTER_PASSWORD`
   (the server refuses to start with the placeholder `change-me`).
3. Start it:

   ```sh
   docker compose up -d
   ```

4. Open `http://<host>:8081`. Sign in with any username and your password. The
   first scan of an empty library starts on its own, and this page shows its
   progress. The admin console is at `/_admin/`.
5. In SpinRack, add the server address (`http://<host>:8081`) and enter the
   password when asked.

Your library is mounted read-only, so LCS never changes your files.

## Docs

- [Configuration reference](docs/CONFIG.md)
- [Remote access](docs/REMOTE-ACCESS.md)
- [OPDS and KOReader sync](docs/OPDS-KOREADER.md)
- [Changelog and upgrade notes](CHANGELOG.md)

## License

[GNU AGPL-3.0](LICENSE).
