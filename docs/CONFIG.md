# Configuration

LCS works with just `GUTTER_PASSWORD` set. Everything else is optional. The
settings keep their `GUTTER_` names from before the server was renamed, so
existing installs keep working.

The config file `/data/config.yaml` is optional. If you save settings in the
admin console (`/_admin/`) it creates the file (mode 0600). Environment
variables override the file, and are never written into it: saving keeps the
file's own values. If you change the scan interval in the console while
`GUTTER_SCAN_INTERVAL` is set, the file records your change but the env var
still wins at the next start.

## Auth

Every endpoint needs an `Authorization` header: Basic (any username plus the
password) or `Bearer <GUTTER_API_KEY>`. Open without one are `GET /healthz`, `/connect`
(where the six digits are typed), and the welcome page that a browser gets at `/`. It
says which app to get and shows the address that was typed, nothing of the library.
**Sign In** on it, or `/?sign-in`, asks for the password and opens the status page.

After ten different wrong passwords a device gets 429 with `Retry-After` for 30
seconds, then longer after each wrong one, up to 15 minutes. An hour without a
wrong one clears it. Trying the same wrong password again doesn't count. A
device is its address; behind a proxy on the same computer, the last address in
`X-Forwarded-For`. Behind a proxy on another computer or in another container,
all devices share one address, and those that signed in before keep working if
they send `X-Device-ID`, as SpinRack does.

### From outside your home

When a device connects over the open internet without https, the status page and
`notices` say so, with its address and what is safer: your password crosses the
internet in the clear. Devices at home, on Tailscale or another VPN, and behind a
proxy with https don't count. OK (`DELETE /admin/notices/{id}`) hides it for 30
days. LCS goes by the address it sees: Docker Desktop, and some routers, show every
device with an address at home, and then it can't tell.

### Guest password

`GUTTER_GUEST_PASSWORD` is a second password for people you lend your comics to.
With it a device reads and downloads everything, and every change is refused with
405: names, matches, reading lists, settings, and also reading places, which stay
on the guest's own device. Guests don't see your places, history or devices, and
can't open `/_admin/` or use KOReader sync. Use another word than your own
password. Leave it out to have no guests.

### Look only

`GUTTER_LOOK_ONLY=true` shows a library to strangers, such as a trial server on the
internet. Everyone gets what the guest password gives, also with your own password or
`GUTTER_API_KEY`: comics open and download, and every change is refused. LCS then never
writes into a comic, and doesn't keep a list of who visited. It goes on scanning, so
you can add comics to the folder.

- To change something yourself, turn it off and start LCS again.
- With `GUTTER_AUTH=off` nobody has to sign in.
- Give it a folder of its own with comics that anyone may have. Everyone who gets in can
  download all of them.
- [The trial server](../trial/README.md) is set up like this.

### Lend one collection for a week

A guest code opens one collection and nothing else: not in the lists, in search, on a
cover, in the catalog for other apps, or at a comic's own address. It needs a password on
LCS, but no guest password.

1. Put the comics in a collection.
2. On LCS's page (`http://<server>:8081`), under **Connect an iPad or iPhone**, choose the
   collection at **What it opens**, then **Show Scan Code**. In the Mac app: **Lend for a
   Week** in the collection's menu.
3. The visitor scans it in SpinRack, under Add server, on your home network.

- **It ends by itself** seven days after you made it. **End Now** ends it at once, and so
  does deleting the collection.
- **One device for each code**, and it has to be used within 15 minutes. Two visitors
  need two codes.
- **The collection stays yours to change.** Take a comic out and the visitor loses it
  too, put one in and they get it.
- **What they downloaded stays on their device** after the end. LCS can't take it back.
- **SpinRack before 1.2** can't scan the code: type the key where the password goes.
  SpinRack is free with one server. A visitor who has one needs SpinRack Pro for a second.
- KOReader sync doesn't take a guest code. Its catalog does.
- The codes are beside the library, not in a backup of it. Going back to LCS 1.3.0 or
  older ends them all.

From a terminal (collections and their numbers are in `GET /collections`):

```sh
curl -u x:PASSWORD -d '{"collection_id": 1}' http://localhost:8081/lending  # a guest code
curl -u x:PASSWORD http://localhost:8081/lending                            # what is lent, until when
curl -u x:PASSWORD -X DELETE http://localhost:8081/lending/ID               # end it now
```

### A key for each device

In the Mac app each scan code holds a new key instead of your password. The first
device that uses it owns it, and it lets that device do what the password does.
Lost an iPad? Remove it in LCS: it is out at once, and the others notice nothing.
Changing the password doesn't touch devices with a key, and devices that were
connected with the password go on working with that.

With Docker, or the program itself, open LCS's page (`http://<server>:8081`) and sign
in. **Connect an iPad or iPhone** there has both ways:

1. **Show the code**: scan it in SpinRack, under Add server. Check the address above the
   button first: it has to be one the iPad can reach, so not `localhost`.
2. **No camera? Use six digits**: on the iPad, open `http://<server>:8081/connect` in a
   browser and type them. That page gives the address and a key to copy into SpinRack.

The six digits aren't a password. They work once, for five minutes, and stop after five
wrong tries, wherever those come from. Only someone who is signed in can make them, and
LCS never writes them down. Without https the key crosses your network as readable as a
password does, so do this at home.

From a terminal:

```sh
curl -u x:PASSWORD -X POST http://localhost:8081/devices/keys           # a key, for 15 minutes
curl -u x:PASSWORD http://localhost:8081/devices/seen                   # who has one: key_id
curl -u x:PASSWORD -X DELETE http://localhost:8081/devices/keys/KEY_ID  # shut that one out
```

Type the key in SpinRack where the password goes. It has to be used within 15 minutes.

The keys are in `device_keys.json` beside the library, as hashes. They aren't in a
backup of the library: going back to an older copy neither shuts a device out nor lets
a removed one in. On a new computer each device needs a new code.

## What LCS keeps about reading

Your reading places, sessions and statistics are in the library file, and so in its
nightly copies. Claude and KOReader sync see them too. They come only from what a device
saves: with **Private reading** on, SpinRack asks for the pages and saves nothing, and
LCS has nothing to show or to copy.

To send a page LCS has to know which one, so for a while there is something left:

| What | How long |
|---|---|
| The log | Names no comic or series that was opened, only what was asked, such as `/comics/{id}/pages/3`. Versions before this one did write the ids; those lines go when the log is full. |
| The comics sent a moment ago, in memory | 5 minutes, so that no other program changes a comic while someone reads it. |
| A copy of a comic on a slow drive, in `reading/` | 2 hours after its last page. Its name is in there. `reading_copies_max_gb: 0` turns it off. |
| Unpacked pages and small pictures of pages | Until the space is needed or you clear it. The names say nothing, but the pictures are there. See [Disk space](#disk-space). |
| That a device was there, and when | A month. Not what it read. |
| A comic that can't be opened | Its name is in the log and under "Why a comic isn't in the library", opened or not. |
| A download from the catalog (OPDS) | The file's checksum, which LCS makes of every comic in time, so that KOReader's places find it. |

## Damaged files

LCS checks its library file at each start. When it is damaged, the newest good
copy in `db-backups` (beside the library) takes its place, with the reading
places that could still be read. Without a good copy LCS makes a new library.
The damaged file is kept as `gutter-damaged-<date>.db` in `db-backups`, and LCS
never removes it.

A `config.yaml` that can't be read is copied to `config-damaged-<date>.yaml`.
LCS starts with the settings it can still read and the defaults for the rest.
The next change to a setting writes a good file.

Both are told on the status page and in `notices` of `GET
/library/refresh/status` for 30 days, or until `DELETE /admin/notices/{id}`.

## Environment variables

| Variable | Default | Meaning |
|---|---|---|
| `GUTTER_PASSWORD` | none | Password for every endpoint. Required unless `GUTTER_AUTH=off`. `change-me` (the compose placeholder) is refused. |
| `GUTTER_GUEST_PASSWORD` | none | A second password that only reads. See [Guest password](#guest-password). |
| `GUTTER_LOOK_ONLY` | `false` | `true`: everyone can read, and nobody can change anything. See [Look only](#look-only). |
| `GUTTER_API_KEY` | none | Optional bearer token for scripts. |
| `GUTTER_AUTH` | unset | `off` disables authentication. Only for a trusted private network, or with `GUTTER_LOOK_ONLY`. |
| `GUTTER_COMICVINE_KEY` | none | ComicVine API key. Looks series up on ComicVine; see [Metadata](#metadata). |
| `GUTTER_READING_LANGUAGE` | none | The language you read in, whose editions come first: `de`, `es`, `fr`, `it`, `nl`, `pl`, `pt` or `sv`. See [Metadata](#metadata). |
| `GUTTER_METRON_TOKEN` | none | A token of your own Metron account, which fills in what ComicVine doesn't have. See [Metadata](#metadata). |
| `GUTTER_METRON_USER`, `GUTTER_METRON_PASS` | none | The older way to use a Metron account. Metron is ending it: make a token instead. |
| `GUTTER_WRITEBACK` | off | `true` turns on writing metadata into your files (also needs a read-write mount). `true` or `false` overrides `writeback_disabled`. |
| `GUTTER_SCAN_INTERVAL` | `30m` | How often to rescan. `off` means manual scans only. |
| `GUTTER_SCAN_QUIET_HOURS` | none | When no scan starts by itself, such as `01:00-07:00`. See [Quiet hours](#quiet-hours). |
| `GUTTER_BACKUP_DIR` | none | A folder on another disk that gets the nightly copies too. See [Copies on another disk](#copies-on-another-disk). |
| `PUID`, `PGID` | unset | Docker: the user and group LCS runs as. See [LCS in Docker](DOCKER.md#run-as-your-own-user). |
| `TZ` | UTC | Docker: your time zone, such as `Europe/Amsterdam`. |

### Reading helper for an AI app

`gutter-server -mcp` answers an AI app such as Claude over standard input
and output, reading your history from another LCS server. It changes two
things, each only while its file is in the folder `LCS_CLAUDE_DIR`: it adds a
series to a queue (`allow-queues`), and saves a match for a series or replaces
a wrong one (`allow-matches`). Without the files it only reads, and sees no pages. No answer is
larger than 48,000 characters: the rest comes when the app asks for it. It is
shown a comic page only while `allow-pages` is there: one at a
time, as a picture that goes to the AI app's maker, and none past the page
you are on unless you ask for it. It uses no config file or
database and opens no port, and it ends when the app closes it. The LCS Mac
app starts it and sets these itself; set them only to run it by hand.

| Variable | Meaning |
|---|---|
| `LCS_READING_URL` | Address of the LCS server to read, such as `http://192.168.1.20:8081`. |
| `LCS_READING_PASSWORD` | That server's password. |
| `LCS_CLAUDE_DIR` | Folder it shares with the LCS Mac app. Without it nothing can be changed. |

For a year of reading, other apps can ask `GET /stats/year?year=2026`: comics
finished, pages, time, the busiest day, pages for each day, and the top series,
writers, publishers and genres by pages. It needs the owner's password. Days are
those of the server's own clock. `GET /stats/table` is the whole reading history
as a spreadsheet: one page with each time something was read, one with every comic
that was finished or begun. Hidden series are left out, and `X-Left-Out` says how
many comics that is.

A cover of your own: send a picture as the body of `PUT /comics/{id}/cover`, or of
`PUT /library/{id}/cover/picture` for a series. `DELETE` on the same address takes
it away. The picture is kept in the library, 700 pixels wide.

Places from YACReader or ComicRack: send `library.ydb`, `ComicDb.xml` or ComicRack's
backup zip as the body of `POST /imports/places`. The answer says what would come
in, and `POST /imports/places/{id}` with its `id` brings that in.
`DELETE /imports/places/{id}` undoes it. `POST /lists/read` takes a ComicRack
reading list (`.cbl`) and says which of its comics are in the library.

## Config file keys

| Key | Default | Meaning |
|---|---|---|
| `port` | `8081` | HTTP port. |
| `comic_dirs` | `[/comics]` | Library folders. |
| `cache_max_items` | `500` | Page cache size. |
| `db_path` | `gutter.db` | SQLite database (`/data/gutter.db` in the container). |
| `cover_dir` | `covers/` next to the DB | Covers and page thumbnails. LCS removes those of comics that left the library, and makes any that are missing again. |
| `backup_dir` | unset | Same as `GUTTER_BACKUP_DIR`. |
| `scan_interval` | `30m` | Same as `GUTTER_SCAN_INTERVAL`. |
| `scan_quiet_hours` | unset | Same as `GUTTER_SCAN_QUIET_HOURS`. |
| `reading_copies_max_gb` | `4` | A comic on a network drive or USB disk is copied to this disk while it is read, so it goes on when the drive drops. This is the most space the copies take; `0` turns it off. A copy goes two hours after its last page, and 5 GB always stay free. |
| `cbr_cache_max_gb` | `2` | Disk cache for unpacked CBR, CB7 and CBT files and drawn PDF pages. See [Disk space](#disk-space). |
| `scan_file_delay_ms` | `0` | Pause between files during a scan, to go easy on slow drives. At `0` a scan reads six comics at once; with a pause, one at a time. |
| `list_all_pdfs` | `false` | `true` lists every PDF, also the ones that look like a bill or a manual. See [Scanning](#scanning). |
| `localcv_db_path` | unset | Your ComicVine dump. See [Metadata](#metadata). |
| `gcd_db_path` | unset | The Grand Comics Database's file (SQLite). Alone, or beside your ComicVine dump. See [Metadata](#metadata). |
| `comicvine_api_key` | unset | Same as `GUTTER_COMICVINE_KEY`. |
| `reading_language` | unset | Same as `GUTTER_READING_LANGUAGE`. |
| `metron_token` | unset | Same as `GUTTER_METRON_TOKEN`. |
| `metron_user`, `metron_pass` | unset | Same as the `GUTTER_METRON_*` variables. |
| `writeback_disabled` | `true` | `false` turns on metadata writeback (also needs a read-write mount). |
| `writeback_originals` | `false` | `true` keeps each comic as it was before details are first written into it, in a hidden folder `.lcs-originals` in its library folder. It takes as much room as those comics. |
| `auto_pipeline` | `false` | After each scheduled scan, match, enrich and write back the new or changed series. |
| `look_only` | `false` | Same as `GUTTER_LOOK_ONLY`. |
| `password`, `guest_password`, `api_key` | unset | Same as `GUTTER_PASSWORD`, `GUTTER_GUEST_PASSWORD` and `GUTTER_API_KEY`. Prefer the env vars. |

See [`config.example.yaml`](../config.example.yaml).

## Disk space

LCS keeps pictures it can make again: covers, small pictures of pages, and the
unpacked pages of CBR, CB7, CBT and PDF comics. The Config page of `/_admin/` shows
how much room they take, sets the most that unpacked pages may take, and clears
them. So does Settings in LCS for the Mac.

- `GET /library/storage`: `covers`, `pages` and `reading` (copies of the comics being
  read) in bytes, and `limit_gb`.
- `PUT /library/storage` with `limit_gb`, from 0.5 to 1000. What is over it goes at
  once, the longest unread first.
- `DELETE /library/storage` clears covers and pages. A comic that is open keeps its
  pages, and comics on a drive that is away keep their covers. The rest is made again
  when someone looks at it.

## Quiet hours

A drive that sleeps at night, or a network drive that is off then, is left alone in
the hours you choose: `01:00-07:00`, or `23:00-07:30` past midnight, by the
server's clock. Set them in `/_admin/` → Scanner, in LCS for the Mac, with
`GUTTER_SCAN_QUIET_HOURS`, or with `PUT /admin/scan/schedule` and
`{"quiet_hours": "01:00-07:00"}` (`off` for none).

- No scan starts by itself, and one runs right after.
- Nothing else reads your comics in the background: no details, covers or check of
  every page. `/healthz` doesn't look at the comics folders.
- A scan that is running when they begin is finished.
- Reading a comic, and a scan you ask for, still wake the drive. What follows a scan
  then may take up to an hour more.

## Scanning

An empty library scans on first start. `http://<host>:8081/` shows a status
page with progress until the scan finishes.

Scheduled scans are counted from the last scan that went well. One that came due
while LCS was off starts about 20 seconds after LCS does. A failed scan is tried
again after the same time, and `last_scan_error` in `GET
/library/refresh/status` says why it failed.

In LCS for the Mac, a scan by the clock waits while the Mac runs on its battery, and
starts within 15 seconds of plugging it in. It is also left out while macOS says that
nothing changed: then one scan a day is made. That goes for folders on the Mac's own
disks and drives plugged into it, not for network drives, linked folders or iCloud.
A comic that is added is found at once either way, and a scan you ask for always runs.

Every folder with comics in it is looked at, at any depth, except:

- hidden folders, whose names start with a dot;
- the recycle bins and system folders of network drives and Windows, such as
  `#recycle`, `@eaDir`, `@Recycle` and `$RECYCLE.BIN`;
- a folder you want to keep out: see below.

A folder that is a link (`ln -s`) is followed, and its comics are listed as if
they were there. A folder is listed only once, so a link to one that is in the
library already adds nothing, and a link to a folder that holds the library is
ignored. When the drive a link leads to is away, its series stay. In Docker, a
link works only when the folder it leads to is in the container too.

An alias made in the Finder is followed when LCS runs on a Mac: the folder it
leads to counts as one of your comics folders for as long as the alias is there.
The same limits as for links apply, and its series stay while its drive is away.
An alias to a single comic isn't followed. LCS in Docker or on Linux can't read
aliases.

To keep a folder out of the library, put a file named `.lcsignore` in it. What is
in the file doesn't matter; it can be empty. The next scan leaves out that folder
and every folder in it. To bring it back, delete the file and scan again: within
30 days its series still have their matches and reading places. On a Mac, press
Command-Shift-Period in Finder to see files whose names start with a dot, or make
the file in Terminal with `touch`:

```sh
touch "/Volumes/Comics/Not these/.lcsignore"
```

Not every file with the right ending is listed:

- **The same comic twice.** With `Saga 001.cbr` beside `Saga 001.cbz`, only the
  CBZ is listed, and what you read or matched in the CBR moves on to it. Both
  stay listed when the CBZ is damaged or has fewer pages (one or two fewer is
  fine). An archive goes before an ePUB, and an ePUB before a PDF.
- **ZIP and RAR.** One that holds the pages of a comic is listed. One with
  documents, other comics or anything else in it isn't, and neither is a piece
  of a RAR that was cut up (`Saga.part1.rar`).
- **PDFs that are documents.** A PDF whose pages are text with little around it,
  such as a bill, a manual or a novel, isn't listed. A scanned document is, for
  its pages are pictures like a comic's, and so is any PDF where it isn't clear.
  One that you read, matched or named stays. The log names each PDF, ZIP and RAR
  that is left out. To list every PDF, set `list_all_pdfs: true`.

LCS looks into these files once, and again when they change.

## CBR, CB7 and CBT files

LCS reads RAR 4 and RAR 5. A CBR that needs a password, is split over several
files, or was packed with a dictionary over 256 MB is listed but can't be read.
Nor can a CB7 that needs a password or unpacks to more than 2 GB. Unpacking a
CB7 can take as much memory as its pages, so LCS does one at a time.

A comic with the wrong ending, such as a RAR called `.cbz`, opens all the same:
LCS looks at what the file really is.

## Pages

On a slow network drive LCS reads the next four pages before you turn to them, and keeps
them in memory (64 MB at most, of all comics together). It does so only once a page took
longer than 40 ms, so a fast disk isn't asked for more than you read.

Pages can be JPEG, PNG, GIF, WebP, AVIF, JPEG XL, BMP, TIFF or HEIC pictures. LCS
sends the last four as JPEG. HEIC needs LCS on a Mac, which has a reader for it,
and so do TIFFs in CMYK or with JPEG inside; elsewhere those pages go out as they
are, and get no cover.

When no file in a comic is named like a picture, the files that are one by their
contents are its pages.

A page that unpacks to more than 256 MB isn't opened. A picture that would take
more than 640 MB of memory to decode (160 megapixels) is sent, but gets no cover
or preview.

A CBZ with whole comics in it, and no more loose pictures than comics, is a pack:
it opens as one comic with a chapter for each. It is unpacked into the disk cache
like a CBR. A comic in it that can't be read is left out, with a line in the log.

`/comics/{id}/pages/{n}?width=1200` gives a page 1200 pixels wide, as a JPEG,
which takes a fraction of the data of a large scan. A spread (wider than tall)
comes twice as wide, so each of its two pages is as sharp as the others. The page
comes as it is when it is no wider, or when the smaller one would be no less data.
The least is 320.

AVIF pages are sent as they
are: iPads and iPhones show them, and so do Macs and today's browsers, but another
reader app may not.

The sizes of a comic's pages (`/comics/{id}/manifest`) are measured once and kept
beside its page previews, so a thick book opens fast the next time too. A changed
file is measured again.

## PDFs

LCS draws each PDF page as a JPEG the first time it's asked for (2048 pixels
wide, or 3072 high for a two-page spread) and keeps it in the disk cache. While
you read, it draws the next two pages ahead, so that they are ready when you
turn to them.

`/comics/{id}/pages/{n}?zoom=2` gives a page drawn twice as large, for reading it
up close. LCS for Mac asks for one when you zoom in. `/comics/{id}/manifest` says
`"zoom": 2` for a comic that has them; every other comic's pages come as they are.

- When a folder has `X 001.pdf` beside `X 001.cbz` or `X 001.cbr`, only the CBZ
  or CBR is listed: it has the original images.
- A PDF over 2 GB, one that needs a password to open, or a damaged one is
  listed but can't be read; the log says why.
- A PDF has no ComicInfo.xml, so its series and number come from the folder
  and file name, and writeback leaves the file alone. The first-page match
  against a ComicVine dump doesn't work for PDFs either; matching by name does.
- Drawing takes up to about 0.5 GB of memory, 0.65 for a page twice as large. On the first PDF after an
  install, LCS prepares its PDF engine, which takes a few seconds.

## ePUBs

LCS reads comic ePUBs: books whose pages are pictures, as manga shops sell them
and Kindle Comic Converter and calibre make them. Pages come in the book's own
reading order, and SpinRack turns them right to left when the book says so.

- A page of text only, such as the credits, is left out.
- A novel isn't listed. Nor is a picture book whose words are text laid over
  the pictures, because the words would be missing.
- A copy-locked ePUB from a store can't be opened and isn't listed. The log and
  `/library/refresh/status` (`locked_epubs`) name it.
- When a folder has `X 001.epub` beside `X 001.cbz` or `X 001.cbr`, only the CBZ
  or CBR is listed. Beside `X 001.pdf`, only the ePUB is.
- Writers, artists, publisher, genres and date come from the book. The series
  is still the folder, and the number comes from the file name first. Writeback
  leaves the file alone.

## Metadata

LCS reads ComicInfo.xml from your files, or MetronInfo.xml in a comic without
one: writers, publisher and genre from the first comic of a series, and the
title, summary and date of every comic. What a match says wins over the file,
and what you typed wins over both. In a very large library, or on a slow share,
the titles can keep coming in for a while after the scan. To look up what each
series is, LCS needs one of these:

- **A ComicVine API key** (free, from your ComicVine account). LCS looks each
  series up on ComicVine, matches the clear ones, and lists the ones it isn't
  sure of for you to decide. ComicVine allows 200 requests an hour of each kind
  (searches, series, lists of issues), and LCS stops at 180, so a large library
  takes a while. When comics have ComicVine's number in their details, as
  ComicTagger and Mylar leave it, LCS matches by that number and the folder's
  name doesn't matter. If the numbers don't agree, it asks you. A comic that
  lands in a matched series is looked up after the next scan, and again over
  two weeks if ComicVine doesn't have it yet. A series ComicVine had nothing
  for is looked up again after three weeks, then less and less often. One that
  still comes out is looked up every month for titles and dates added since.
- **Your own ComicVine dump** (`localcv_db_path`). It also knows many files by
  their contents. Metron, GCD and a key only add to it. LCS does not ship one.
  With a new file LCS goes through the whole library once, and then through
  what each scan finds, and lists its guesses for you to decide. A file that is
  missing, damaged or something else is named in the log and at
  `/admin/match/data`; restart LCS once it's in its place.
- **The Grand Comics Database alone** (`gcd_db_path`), for matching without a key or
  a ComicVine dump. It is free for anyone with an account at
  [comics.org](https://www.comics.org/download/), also for commercial use, as long as
  you say where it comes from. LCS finds series by name, year and number, lists its
  guesses for you to decide, and takes titles, dates, credits and summaries from it. It
  has no covers, and LCS reads only its English-language comics from the US. With a
  ComicVine key set, the key is used and this file isn't.

**A Metron account beside either of them** fills the gaps. Make a free account at
[metron.cloud](https://metron.cloud), make a token there, and set it as
`GUTTER_METRON_TOKEN`. When LCS has nothing else to do, it asks Metron about the
issues of your matched series that ComicVine doesn't have or says nothing about:
title, date, summary and who made them. It only fills in what is empty, and a match
still comes from ComicVine or your dump, so the account does nothing by itself.
Metron allows 20 requests a minute and 5,000 a day, so this takes a while. Comic data
from Metron is licensed under
[CC BY-SA 4.0](https://creativecommons.org/licenses/by-sa/4.0/).

**Editions in your language.** With `reading_language` LCS puts editions in that
language first, and takes them when it matches by itself. It knows an edition by its
publisher, such as Cross Cult or Panini Verlag, because ComicVine doesn't say the
language. A series without such an edition is matched with the original, and where
either can be meant LCS asks you. A folder or file that names a language, such as
`Saga (French)`, or comics whose details name their publisher, go by that. Series that
are matched already stay as they are.

You can change a match, take it off or undo it at any time. A match never
renames, moves or changes a comic file unless you turned on writing (below),
and reading progress and details you typed in stay.

## Letting LCS write to your files

Writeback is off by default, and the library is mounted read-only (`:ro` in
`compose.yaml`). To turn it on, do both:

1. remove `:ro` from the comics volume, and
2. set `GUTTER_WRITEBACK=true` (or `writeback_disabled: false` in the config
   file).

On a read-only mount writeback stays off whatever the setting says.

What it writes: a ComicInfo.xml inside each changed comic file. It writes when
details change in LCS: a match, by your ComicVine key or a matching data file, or
an edit in the app. What changes while writeback is off waits, and is written once
it is on.

**Before you turn it on**, see what waits. `GET /admin/writeback` says how many
comics (`waiting`), `GET /admin/writeback/waiting` which ones, and
`GET /admin/writeback/preview/{id}` what would change inside one of them, field by
field, old and new. None of these changes anything. To write new edits only, turn
it on with `PUT /admin/writeback` and `{"enabled": true, "only_new": true}`: the
comics that wait stay as they are until something new is known of them. A comic is
always written whole, so its older edits then go in too.

What goes into a file:

- What you typed for that comic comes first, then what the match says of that
  very issue. Writers and artists are the issue's own: nobody is put on an issue
  because they worked on another one. A writer or artist you typed for the whole
  series fills in where a comic names nobody.
- The year, month and day are the issue's. The year the series began goes into
  Volume, unless the comic has a Volume already.
- What LCS worked out itself, such as the series' name from the folder, only
  fills empty fields.

Everything else in the file stays as it was, page notes and the note some comics
carry in the archive itself (a zip or RAR comment) included. A comic with nothing
to change isn't touched. A comic whose ComicInfo.xml can't be read in full
(damaged, or in an unclear text encoding) is left alone, and the reason shows as
`writeback_error` in the series.

CBR, CB7 and CBT files are converted to CBZ when written, and so is a RAR or 7z
called `.cbz`, which keeps its name: everything in the file goes into
the new `.cbz`, that is read back and checked, then the original is deleted. A
file that is damaged or can't be read in full stays, and its details are kept
in LCS only. Back up your library first.

With `writeback_originals: true`, or `"keep_originals": true` when you turn it on,
each comic is first kept as it was in `.lcs-originals`, a hidden folder in its
library folder, under the same path. That is once per comic, before the first
change, also for a CBR that becomes a CBZ. Nothing deletes these; they take as much
room as the comics they are of. When the disk would get less than 2 GB free, the
comic isn't written. To go back, copy the file from there over the comic.
`GET /admin/writeback/originals` says how many there are and where.

## Upgrading

Back up `/data` first (see Backups below), then:

```sh
docker compose pull && docker compose up -d
```

Read [CHANGELOG.md](../CHANGELOG.md) for what each release changes on first
start. To stay on one release, set the image tag to its version (for
example `ghcr.io/rthaines211/gutter-server:0.2.0`) instead of `latest`.

### Going back to an older version

The first time a new version starts, it copies the library file before changing
anything, to `db-backups/gutter-before-update-<date>.db` beside `gutter.db`. The
last three are kept. To go back:

1. Stop LCS.
2. [Restore](#backups) the dated file, with the newer version.
3. Start the older version, without starting the newer one in between.

[Going back to an older LCS](GOING-BACK.md) has the steps for a Mac and Docker, and
what you keep. A version after 1.3.0 that finds the library of a newer one stops
and changes nothing.

Anything you read or changed after the update isn't in the copy. If the copy
can't be made, for example on a full disk, LCS says so in its log and starts
anyway.

## Backups

LCS copies its library file every night after 3:00, or as soon after that as
it runs, to `db-backups/gutter-nightly-<date>.db` beside `gutter.db`. Each copy
is checked, and the last seven are kept. An empty or damaged library makes no
copy, so it can't push the good ones out. To go back to one, restore it
as below.
They are on the same disk as the library, and go with it when it breaks.

### Copies on another disk

Name a folder on another disk, and each nightly copy goes there too: `backup_dir`, or
**Copies on another disk** in the console (`/_admin/`, Config). LCS makes a folder
`LCS copies <id>` in it, checks each copy there, and keeps the last seven.

- **The disk isn't connected?** LCS says so on its status page and tries again each
  hour. Everything else goes on. It never makes the folder you named, so a disk that is
  away can't fill this one.
- **Docker:** add the folder to the container first, such as
  `- /mnt/otherdisk/lcs:/backup`, and name `/backup`.
- **A cloud folder** (iCloud Drive, Dropbox) works too. What you read goes to that
  company then. Passwords and keys aren't in a copy.
- To go back to one: stop LCS, and `-restore` it as below.

Other apps: `GET /library/copies` says `dir`, `last` and, when tonight's copy isn't
there, `problem`. `PUT` with `dir` changes it, and answers once the first copy is made.

### Back up by hand

To make one, also while LCS runs:

```sh
gutter-server -config /data/config.yaml -backup /somewhere/else/my-library.db
```

In Docker: [LCS in Docker](DOCKER.md#back-up).

To go back to it, or to any file in `db-backups`, stop LCS and run:

```sh
gutter-server -config /data/config.yaml -restore /somewhere/else/my-library.db
```

It holds matches, reading places, lists, collections and history, and not the
comics, covers, passwords or `config.yaml`. LCS checks the file before it changes
anything, and keeps the library it replaces in
`db-backups/gutter-before-restore-<date>.db`, which it never removes. Reading
places newer than the backup's stay; `-backup-places` goes back to the backup's.
The next scan adds comics that came since, and every device gets the whole library
at its next sync. In the LCS Mac app these are Settings → Advanced → Back Up Now
and Restore.

The file also moves LCS to another computer: run `-restore` there before the
first start and add your comics folders, which may be in another place. LCS
finds the comics by their place inside those folders. Where there was no library
yet, the scan settings come along too. Passwords, keys and addresses don't:
the file has none, so set those again.

Everything LCS keeps is in the `/data` directory (`./data` in the compose
file). Stop the container before copying it (`docker compose stop`), and never
open the live database from the host: SQLite in WAL mode can be corrupted that
way.

To snapshot a running server, run from the compose directory:

```sh
VOLUME=$PWD/data scripts/gutter-db-backup.sh
```

Snapshots land in `data/db-backups/` (inside `VOLUME` when it is a host path). The script fails if it can't find the
database. See its header for the other settings (`DB_FILE`, `OUT_DIR`, `KEEP`).

## When a comic won't open

`/comics/{id}/info`, its pages, cover and the rest answer a failure with a
sentence for the reader and a code for the app:

```json
{"error": "This comic is locked with a password, so it can't be opened.", "code": "locked"}
```

| Code | What is wrong |
|---|---|
| `damaged` | The file can't be read: it has no whole page, or isn't a comic at all. |
| `incomplete` | It was cut off, by a download for example. The pages that arrived in full open; only `unreadable_comics` has this code. |
| `locked` | It needs a password, or (an ePUB) its store copy-locked it. |
| `empty` | The file is empty, or has no pages in it. |
| `too_large` | More than can be unpacked or drawn here. |
| `unsupported` | Packed in a way LCS can't read. A CB7 with a password can end up here too. |
| `slow` | It took too long. Looked at again after the next scan. |
| `drive_away` | The drive or share it is on isn't connected. |
| `drive_stuck` | The drive is connected as far as anyone can tell, but doesn't answer. Try again in a moment (`Retry-After`). |
| `missing` | The drive is there and the file isn't. |
| `no_access` | LCS may not read the file. |
| `disk_full` | No space left to unpack it. |
| `damaged_page` | This page only; the others open. |
| `too_large_page` | This page only: it unpacks to more than 256 MB. |

Statuses are 404 for a comic or page that isn't there, 500 for one that
doesn't open and 503 for `drive_stuck`. A comic with no pages still gives its `info` with status 200,
with the code beside `page_count: 0`. An error without a code isn't about the
comic. Treat a code you don't know as one without.

A comic that opens with something wrong answers `info` as usual, with
`"incomplete": true` when it was cut off, and `"damaged_pages": [5]` for the
pages of a CBR or CB7 that can't be unpacked, or only with a flaw. Pages count
from 0, and a damaged one keeps its number. Neither file is ever changed: not
converted, and no details written to it. When a complete copy takes the place of
an incomplete one, the reading place, bookmarks and chapters stay with their
pages, and a comic that was read to the end goes on at the first new page.
A cut off ePUB or CB7 doesn't open.

A request about a comic answers within 20 seconds when its drive is stuck. After
8 seconds LCS asks the drive for a few bytes: one that is only slow gives them,
and the request goes on for as long as it needs. Saved covers and page previews
don't need the drive. A download has no time limit while the device keeps taking
it in; one that takes nothing for 5 minutes is ended.

Pages, previews and covers carry an `ETag` and `max-age=300`. A comic that is
swapped for another file of the same name has new ones at once, whatever the
date of that file. LCS notices when someone opens the comic or looks at its
cover, and else at the next scan. The reading place stays at the same page
number, or goes to the last page of a shorter copy.

`GET /library/refresh/status` lists the comics with something wrong in
`unreadable_comics` (`id`, `series_id`, `path`, `code`, `text`), 200 at most,
and says how many there are in `unreadable_comic_count`. LCS looks at the start
of each comic, once, and again when the file changes. It doesn't notice a page
that is damaged further on: that takes a check of every page.

### Checking every page

`POST /library/check` reads every page of every comic, once. It changes nothing
and needs no disk space, but reads your whole library, so it can take hours. It
reads one comic at a time, and waits while a scan runs and until nobody has
turned a page for 30 seconds. `DELETE /library/check` stops it, and answers when
the drive isn't read any more. The next `POST` goes on from there, also after a
restart. Once a check is done, a `POST` starts a new one.

`GET /library/check` says how it goes: `state` (`never`, `running`, `waiting`,
`stopped` or `done`), `waiting_for` (`scan`, `reading` or `quiet_hours`), `checked`, `total`, and
`skipped`: comics that couldn't be read now, because their drive isn't connected
for example. After it is done, that also counts comics that are new or changed.

What it finds is in `unreadable_comics`, until the file changes, with two more
codes. `damaged_pages`: the comic opens, and the pages in `damaged_pages`, counted
from 1, are damaged. `drive_error`: the drive is there and can't read the file.
A comic is on the list only when it was wrong twice in a row. A picture that was
already spoiled when the comic was made can pass, and so can a flaw in a PDF.

A comic that is still being copied into the library is left for the next scan:
one that was changed in the last two minutes, and that grows while the scan
looks at it for three seconds or isn't a whole comic yet. It isn't listed, or
stays listed as it was. `still_copying` says how many there were, and LCS scans
again a minute later, then less and less often until none is left.

### Comics you own twice

`POST /library/duplicates` looks for comics that are there more than once, in all
your comics folders, and for files beside a listed comic that LCS leaves out.
The browser page shows them under **Owned twice**. LCS only lists them: it never
deletes a comic.

`GET /library/duplicates` answers `state` (`never`, `running`, `stopped` or
`done`), `compared` and `total`, `extra` (the bytes that all but the largest file of
each comic take) and `groups`. The `kind` of a group says how sure it is:

- `exact`: the files are the same to the byte;
- `same_pages`: two CBZs with the same pages and other details in them, which are
  found when their names are alike too;
- `same_issue`: matched to the same issue on ComicVine, or the same name beside
  each other in another kind of file. These can be different scans, so look before
  you delete one.

`DELETE` stops it. It waits while a scan runs or someone reads. The report is
forgotten at a restart. Two names for one file (a link) count once. A copy made in
the Finder on the same Mac disk may take no extra space, which LCS can't see.

## Comics that are only in the cloud

On a Mac, iCloud Drive can take a file off the disk and download it when a program
reads it. LCS lists such a comic by its name and doesn't read it, so a scan downloads
nothing. What LCS knew of a comic before stays. A PDF, ePUB, ZIP or RAR that is new
isn't listed until it is on the disk: only what is in it says that it's a comic.

`cloud_folders` in `GET /library/refresh/status` names the folders with such comics
(`path`, `comics`, `text`). To have them read, right-click the folder in Finder,
choose **Download Now** or **Keep Downloaded**, and scan again.

When someone opens or downloads one of these comics, LCS has macOS fetch it. After 15
seconds the answer is `in_cloud`, and the download goes on. Dropbox, OneDrive, Google
Drive and Box do the same through macOS, and LCS treats them alike.

## A drive inside a comics folder

A drive or share can be mounted on a folder inside a comics folder. When it goes
away its series stay, as they do for a comics folder that goes away. If you stop
using it for good, take the comics folder out of LCS and add it again, or put
the comics in the folder itself.

## Why a comic isn't in the library

`GET /library/why?path=/full/path/to/file` says in a sentence why a file isn't
listed and what to do about it. A folder can be asked about too. It reads, and
changes nothing.

```json
{"path": "/comics/Saga/Saga 005.7z", "listed": false, "code": "packed",
 "text": "LCS goes by the end of the name. If there are comic pages in this file, rename it to end in .cb7 and scan again."}
```

| Code | Why |
|---|---|
| `listed` | It is in the library as `comic_id`, in the series named in `series`. With another code and `listed: true` it is there and can't be opened. |
| `outside` | It isn't in a comics folder. |
| `hidden`, `bin` | It, or a folder it is in, starts with a dot, or is the drive's own or its trash. |
| `ignored` | It is in a folder with a file named `.lcsignore` in it. |
| `packed`, `picture`, `ebook`, `unfinished`, `wrong_kind` | It isn't a comic by its name. |
| `alias` | A Finder alias. The text says where it leads and why its comics aren't listed. |
| `no_comic`, `document`, `piece` | A ZIP or RAR without the pages of a comic in it, a PDF of text, or one piece of a RAR that was cut up. `damaged`: a ZIP or RAR that can't be read. |
| `novel`, `locked`, `unsupported` | An ePUB that can't be shown as a comic. |
| `better_copy` | The same comic lies beside it in a better kind of file, named in `instead`. |
| `same_issue`, `same_file` | Another file, in `instead`, is listed for this issue. |
| `other_run` | Its folder has the name of one on another disk, with another run of the series. |
| `in_cloud` | iCloud Drive, or another cloud, keeps the file off this Mac. See [Comics that are only in the cloud](#comics-that-are-only-in-the-cloud). |
| `drive_away`, `no_access`, `missing` | The file can't be read now. |
| `empty_folder` | The folder has nothing in it. |
| `hidden_series` | It is in a series that you hid. |
| `copying` | The last scan found it half copied. |
| `scanning`, `not_scanned` | A scan hasn't come to it yet. |

`GET /library/arrived` says what came since you asked last, for a notification:
`comics`, `series` (the five with the most new comics, each with `comics`, its first
new comic's `comic_id` and `title`), `series_count`, and `latest`, which goes in
`since` the next time. Without `since` it only gives `latest`. What a library's first
scan finds isn't news, and neither are hidden series.

`GET /library/refresh/status` has the outcome of the last scan in `found`
(`new_series`, `new_issues`, `removed_series`, `removed_issues`), which is null
when no scan went well since LCS started. A comic that only got another name or
place counts as neither. `skipped_folders` names the folders the scan couldn't
read (`path`, `code`, `text`).

`POST /library/changed` tells LCS that something in a comics folder changed. It
scans once nothing has changed for 5 seconds, at the latest after 30, and waits
longer when scans take long. Nothing happens while `scan_interval` is `off`. The
Mac app sends this when macOS says that a folder changed; a script on another
system can too.

`PUT /library/folders` is for the Mac app alone: it gives the server another list of
comics folders while it runs. It needs the key that the app started the server with
(`LCS_APP_KEY`, sent back as `X-LCS-App-Key`), so the password isn't enough to have
other folders shared. For a folder that was renamed while no server ran, the app
sets `LCS_MOVED` to `{"where it was": "where it is"}`.

`next_scan_at` is when the next scan by itself is, quiet hours counted in, and null
when LCS only scans when asked. `waits_for_power` is true when a scan is due and starts
once this Mac is plugged in.

`POST /library/refresh?folder=<path>` scans one comics folder and leaves the others
alone. It answers 202, 404 when that isn't one of the comics folders, 503 when its
drive is away and 409 while a scan runs. `folder_scan` in the status says how it goes:
`path`, `running`, then `new_issues`, or `failed` or `stopped`. `whole_library` is true
when LCS had to look at everything: a comic was gone or moved, a series has comics in
another folder too, or nothing was scanned yet.

`DELETE /library/refresh` stops the scan that runs. It answers 202, and the scan ends
within a moment, after the series it is at; 409 when none runs. What it found stays,
nothing is removed, and `stopped` is true until the next scan.

`POST /library/{id}/refresh` scans one series: new comics in its folders and
files that changed. It answers 202, and `series_scan` in the status says how it
goes: `running`, then `new_issues` and `removed_issues`. `whole_library` is true
when a comic was gone or moved, or came in a new folder. Only a look at
everything can tell what happened then, so that is what LCS did. `gone` means the
series left the library.

## Smart lists

A smart list has the series that fit its rules, now and later. `GET /smart-filters`
lists them, `POST /smart-filters` makes one, `PUT` and `DELETE /smart-filters/{id}`
change and delete it, and `GET /smart-filters/{id}/series` has its series.

```json
{"name": "Short and Unread", "match": "all", "conditions": [
  {"field": "status", "op": "eq", "value": "unread"},
  {"field": "issue_count", "op": "lte", "value": "6"}]}
```

`match` is `all` (every rule has to fit) or `any` (one is enough). A change without
`match` leaves it as it was.

| `field` | What it is about | `op` |
|---|---|---|
| `name` | The series' name, capitals and accents left aside | `eq`, `neq`, `contains`, `any_of` |
| `folder` | The folder it is in. `eq` means in that folder or in one inside it: `Marvel`, `Marvel/Star Wars`, or a whole path that starts with `/` | the same |
| `publisher`, `genre`, `writer`, `penciller` | One name each | the same |
| `status` | `unread`, `in_progress`, `completed` | `eq`, `neq`, `any_of` |
| `file_type` | `cbz` (ZIP too), `cbr` (RAR too), `cb7`, `cbt`, `pdf`, `epub`. `eq`: at least one of its comics is; `neq`: none is | `eq`, `neq`, `any_of` |
| `issue_count`, `year` | Whole numbers | `eq`, `neq`, `gt`, `gte`, `lt`, `lte`, `any_of` |
| `date_added`, `last_read` | Days ago. A series nobody opened fits neither rule about `last_read` | `within_days`, `not_within_days` |

`any_of` takes several values with a `|` between them.

A rule that can never fit a series, such as letters for a year, is refused with a
400: `{"error": "\"abc\" isn't a year. Type all four digits, such as 1986.", "rule": 1}`,
where `rule` counts from 0. Lists that were saved before LCS looked stay as they are.

## Hiding a series

`PUT /library/hidden` with `{"series_ids": ["..."], "hidden": true}` takes series out
of every shelf, list, search and catalog, on devices too after their next sync. The
files aren't touched, and neither are reading places, matches, collections and queues:
with `false` all of it is back. `GET /library/hidden` is the one list that has them.
Annuals go with the series they are shown in. A hidden series is still scanned, and
stays hidden when its folder gets another name.

## Editing details from a device that was offline

`PATCH /series/{id}/metadata` and `PATCH /comics/{id}/metadata` take `edited_at`, when
the details were typed, in milliseconds since 1970. A field typed later somewhere else
keeps its value, and the answer names it: `{"kept_newer": ["title"]}`. Without
`edited_at`, as from older apps, the edit counts as typed now.
