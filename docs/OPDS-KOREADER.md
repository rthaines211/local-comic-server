# OPDS and KOReader sync

LCS serves an OPDS 1.2 catalog for e-ink and third-party reader apps, and
a KOReader sync ("kosync") server so KOReader and the SpinRack app share
reading progress.

Both use the same password as everything else: `GUTTER_PASSWORD` (any
username), or the API key.

## OPDS catalog

Catalog URL: `https://<your-lcs-host>/opds/`

| Path | Feed |
|---|---|
| `/opds/` | Navigation root |
| `/opds/reading` | Issues you've started (acquisition) |
| `/opds/recent` | 50 newest series by add date |
| `/opds/series?page=N` | All series, A to Z, 100 per page |
| `/opds/series/{id}?page=N` | One series' issues, 100 per page (acquisition) |
| `/opds/next-up` | The next issue of each series you're reading, newest first (acquisition) |
| `/opds/collections`, `/opds/collections/{id}` | Your collections, and the series in one |
| `/opds/queues`, `/opds/queues/{id}` | Your reading lists, and the series in one |
| `/opds/arcs`, `/opds/arcs/{id}` | Story arcs, and the issues of one in order |
| `/opds/publishers`, `/opds/writers`, `/opds/years` | Each with `?name=` for the series of one |
| `/opds/search?q=` | Series whose name, writer or publisher contain every word, and a line that leads to the issues found. "batman 12" finds the issue at once |
| `/opds/search/issues?q=` | Issues (acquisition) |
| `/opds/opensearch.xml` | OpenSearch description for search |
| `/opds/download/{id}` | The original CBZ, CBR, PDF or ePUB, byte for byte |

Collections, Queues and Story arcs only show when there are any. Lists longer than
100 have `next` and `previous` links, which reader apps follow by themselves.

Next Up is what comes after the last issue you finished. A series isn't there while
its last issue is half read: that one is under Continue reading. Guests don't get
either.

Each issue entry has:

- an acquisition link to the raw archive (`application/vnd.comicbook+zip` or
  `application/vnd.comicbook-rar`);
- cover and thumbnail links (`/comics/{id}/cover`);
- an OPDS-PSE stream link, `/comics/{id}/pages/{pageNumber}`, with
  `pse:count`, plus `pse:lastRead` (0-based) and `pse:lastReadDate` when you
  have progress on it.

Add `?width=1000` to a page's address and it comes 1000 pixels wide. KOReader does
that by itself, with the width of the e-reader's screen: only it gets a stream link
that ends in `?width={maxWidth}`. Other apps can know a comic by its stream link,
so theirs stays as it was.

### Checked on every pull request

`server/opds_readers_test.go` walks the whole catalog, checks each feed against the
official OPDS 1.2 rules, and opens it with the code of KOReader, Foliate and Thorium
Reader. To run it, see `server/testdata/opds/fetch.sh`. Making an app of your own?
[READER-APPS.md](READER-APPS.md) is for you.

### Setting up clients

- **KOReader**: Search (the magnifying glass) → OPDS catalog → ☰ at the top left →
  Add catalog. URL `http://<host>:8081/opds/`, any username, your LCS password. Tap an
  issue, then **CBZ** to download it or **Page stream** to read without downloading.
  Only a downloaded comic keeps its place in SpinRack: KOReader sends none while it
  streams.
- **Panels** (iPad, iPhone): Library → Connect Service → OPDS, then a name, the same
  URL, any username and your password. OPDS needs Panels' subscription or one-time
  purchase. The steps are from
  [Komga's guide](https://komga.org/docs/guides/panels).
- **KedaReader, Kasane Reader** (iPad, iPhone): add an OPDS catalog with the same URL and
  login.
- **Chunky** (iPad) isn't in our list. Its maker's App Store page, last updated in 2020, names
  Calibre and Ubooquity but not OPDS, and its website is gone. Komga's guide says its paid upgrade can
  add an OPDS server, and that it stopped working with newer Komga servers.

None of these iPad apps has been tried with LCS. If one of them asks for a login and keeps
failing, put it in the address: `http://me:<password>@<host>:8081/opds/`.

## KOReader sync

Open a comic in KOReader, tap the top of the page, and go to Tools (the crossed
tools) → Progress sync:

1. **Custom sync server**: `http://<host>:8081/kosync`. KOReader fills in `https://`:
   take the `s` out, unless you have a proxy with https.
2. **Register / Login**: any username, your LCS password, then Login. Register works
   too. A wrong password is refused.
3. **Automatically keep documents in sync**: turn it on. Without it you have to press
   Push progress yourself.

Your place goes to LCS when you close the comic, and SpinRack has it at its next sync.
Read on in SpinRack, and KOReader asks "Sync to latest location?" when you open the
comic again.

Checked on January 1, 2027 with KOReader 2026.07.1 for desktop, on Linux: adding the
catalog, downloading, streaming, the place from KOReader in what SpinRack syncs, and
SpinRack's place in KOReader.

| Endpoint | |
|---|---|
| `POST /kosync/users/create` | Register; succeeds with the right password (no auth headers needed) |
| `GET /kosync/users/auth` | Login check |
| `PUT /kosync/syncs/progress` | Push progress |
| `GET /kosync/syncs/progress/{document}` | Pull progress |
| `GET /kosync/healthcheck` | Liveness, no auth |

KOReader sends `x-auth-user` and `x-auth-key` headers, where the key is the
MD5 of what you typed as password. LCS accepts the MD5 of the LCS
password or of the API key, plus HTTP Basic or Bearer for other clients.

### How documents map to comics

KOReader names a book by a digest it computes on the device:

- **Binary** (the default "document matching method"): an MD5 over 1 KiB
  samples at offsets 0, 1 KiB, 4 KiB, 16 KiB … 1 GiB. OPDS downloads are the
  original bytes, so a comic downloaded from LCS has the same digest as
  the file in the library.
- **Filename**: the MD5 of the file name. This only matches if the file on
  the device keeps its library file name.

LCS stores both digests per comic in `kosync_documents`. A digest is
recorded when the comic is downloaded through `/opds/download/{id}`. When
KOReader asks about a digest LCS doesn't know, LCS digests every new or
changed library file (at most once every 5 minutes) and tries again. Each
file costs about 12 KiB of reads.

Progress from a book that isn't in the library is still stored and returned,
so several KOReader devices can sync it with each other.

### How pages map to progress (CBZ)

KOReader opens a CBZ as a paged document. Its `progress` is the 1-based page
number as a string, and `percentage` is page ÷ total. LCS's
`reading_progress.current_page` is a 0-based page index, and
`current_page == total_pages` means finished.

| KOReader | LCS |
|---|---|
| page `p` of `T` (p < T) | `current_page = p − 1` |
| page `T` (last page) | `current_page = T` (finished) |
| LCS `current_page = c` | page `min(c + 1, T)`, percentage page ÷ T |

`total_pages` is LCS's own count of image entries in the archive.

A KOReader push is written to `reading_progress`, so the SpinRack app sees it
on its next sync. When KOReader pulls, LCS returns KOReader's last push.
If the SpinRack app has saved progress since then, on a different page, LCS
returns that instead, with device `SpinRack` and device_id `gutter-server`.

### Late pushes

KOReader doesn't say when a page was read. An e-reader that was away for weeks sends
its old page as soon as it is back, and one for each day it was offline. So a push
that goes back to an earlier page counts only from the device whose place it is.
From another one it is held, and the newer place stays. If that device then sends a
different page 20 seconds or more later, somebody is reading there, and it counts.
Going forward always counts.

So a finished comic that you start again on the e-reader is taken up at the second
push, not the first.

### Known limits

- **Page order**: the mapping assumes KOReader (MuPDF) and LCS count and
  sort the same images. Archives with stray non-image files, or page names
  that sort differently, can be off by a page or more.
- **CBR**: KOReader may not open CBR files at all. In the OPDS feed, a CBR
  gets a PSE stream link only once its page count is known (after someone
  has opened it). LCS doesn't extract a whole CBR just to build a feed.
  CBRs can always be downloaded.
- **Renamed and re-packed files**: LCS keeps the digests a comic had before, so
  a copy on the e-reader still finds its place after a rename or after details
  were written into the file. If another edition with a different number of pages
  comes in its place, the old copy no longer counts for it. A rename from before
  this version isn't known: download such a comic once more.
- **Reflowable formats**: EPUB-style progress (xpointers) has no page
  number. For those LCS uses percentage × total pages. This only matters
  if a non-comic ends up matched to a comic.
- **Timestamps** have one-second resolution. On a tie, KOReader's push wins.
- **Sub-path proxies**: feed links are absolute paths (`/opds/...`, `/comics/...`).
  Serving LCS under a URL prefix such as `https://host/gutter/` is not
  supported.
- **One user**: every username shares the same library and progress.
