# Changelog

## Unreleased

### New

- **Look only** (`GUTTER_LOOK_ONLY=true`): show a library to strangers. Everyone can read
  and download, and nobody can change anything, not even with the full password.
- **A trial library to start with one command** (`trial/start.sh`): ten newspaper comics from
  1897 to 1929, free to read, that nobody can change (trial/README.md).
- **A guide for Intel Macs.** LCS, the app, needs Apple silicon; its server runs on older
  Macs too, and starts by itself when you log in (docs/INTEL-MAC.md).
- **Find Chapters works in LCS, the Mac app.** It reads the pages with the Mac's own text
  reader, so there is nothing to install. It also finds headings such as "Chapter Two" and
  "Part 3", and not only a series' name with a number.
- **See what differs between two copies of your library.** `scripts/compare-libraries.sh`
  names every series that is in one and not in the other, and where its comics went.
- **Names and titles without a ComicVine key.** Choose the Grand Comics Database's file,
  free from comics.org, as the matching data, and LCS finds your series in it by name,
  year and number. Nothing is asked online.
- **A welcome page instead of a password box.** Someone who opens LCS's address in a
  browser reads which app to get and how to connect it. It tells nothing of your library.
  Sign In on it goes to the page you know.
- **New pictures on GitHub,** of LCS itself and of SpinRack as it looks today. One moves.
- **The Docker image has a second name,** `ghcr.io/rthaines211/lcs`. The old one,
  `gutter-server`, stays and gets every version too, so you have nothing to change.
- **LCS's web pages look like LCS:** the shop sign, paper by day and ink in the dark, on a
  phone and on a wide screen. The steps to connect an iPad stand beside the scan code.
- **A long series opens at once in other reader apps.** LCS keeps how many pages each
  comic has, also before it has read the comic's details, so a second visit to a series
  of 600 opens none of its files. Damaged comics aren't tried again at every visit.
- **The server can be built for Windows,** as a first step. There is no LCS for Windows
  to download. A library has the same ids there as on a Mac (docs/WINDOWS.md).
- **Claude shows what LCS lets it do in plain words,** such as "Find series" and "Your
  queues", in its list of tools.
- **Right to left is kept with the series.** Say once that a manga reads right to left,
  and every iPad, iPhone and Mac opens it that way, also a SpinRack you have already.
- **Stars for a series,** one to five. They are in your backups and on every device that
  shows them.
- **Choose how a new device starts.** How a page fits, which way it turns and where you
  tap: a new iPad opens its first comic the way you like. Devices you have keep their own.
- **An old edit can't undo a newer one.** Details typed on an iPad that was offline no
  longer replace what you typed on the Mac since. The app is told which ones were kept.
- **The server's web page says what is going on and what to do next,** in plain words:
  comics being read, no comics yet, a drive that isn't connected, a scan that failed. With
  a button to scan again.
- **Reading lists keep their order** among each other on every device that sends it.
- **Lend one collection for a week.** Pick a collection and LCS makes a guest code for it.
  A visitor scans it in the SpinRack they already have and sees those comics and nothing
  else. After seven days it ends by itself, and you can end it sooner. What they read stays
  on their own device, and your places don't show.
- **Connect an iPad from LCS's own web page.** Sign in, press Show the code, and scan it
  in SpinRack: nothing to type. For Docker and NAS boxes, where there is no LCS window.
- **No camera? Use six digits.** LCS shows them for five minutes. Type them on the other
  device's `/connect` page and it gets a key of its own. They work once.
- **Nightly copies on another disk.** LCS copies your library each night, and now also to
  a folder you choose: a second disk, a NAS or a cloud folder. When the disk isn't
  there LCS says so, and everything else goes on.
- **Less waiting on a slow network drive.** Once a page was slow, LCS gets the next four
  ready before you turn to them. In a test with a slow drive a page came in 34 ms instead
  of 128.
- **KOReader's setup is written down step by step,** and tried with the real KOReader for
  desktop: the catalog, downloads, page streaming, and your place going both ways
  (docs/OPDS-KOREADER.md).
- **Reading privately leaves no name in LCS's log.** The log said which comic each page
  came from, also with Private reading on in SpinRack. Now it says only that a page was
  asked for. Lines an older version wrote go when the log is full. All that is left, and
  for how long: "What LCS keeps about reading" in docs/CONFIG.md.
- **Claude can look at a comic page with you, if you let it.** Ask about the page that is
  open on your iPad, and Claude sees that page. It is off until you turn on "Let Claude
  see comic pages" in LCS, because each page you ask about is sent to Anthropic, the
  company that makes Claude. Claude doesn't get a page past the one you're on, unless
  you say you want to see it.
- **Ask Claude how your comic year was.** It tells you the comics you finished, the
  pages, the time, your busiest day and what you read most, for this year or any other.
  The same numbers are at `/stats/year` for other apps. The question is ready-made in
  Claude's menu.
- **Claude can put a wrong match right.** It sees what a series is matched to, may pick
  any of the choices LCS offers, and can replace a match after your yes. Two series of
  the same name and year are told apart.
- **Claude goes on working when you change LCS's port or password,** without opening
  it again.
- **Large libraries fit in Claude.** Answers that grew with the library come in parts
  now, and every series that waits for a match can be reached.
- **Each iPad and iPhone gets a key of its own** when it scans the code. A lost one can
  be removed: it is out at once, and nobody else has to type a new password. Devices
  that are connected already go on working as they are.
- **Devices can hear of new comics the moment a scan finds them** (`/library/events`),
  for reader apps that ask for it. SpinRack doesn't yet.
- **A free Metron account fills in what ComicVine doesn't have.** With a ComicVine key
  and your own account at metron.cloud, an issue that ComicVine lacks, or says nothing
  about, gets its title, date, summary and creators from there (`metron_token`). It
  never changes a detail that is there already.
- **Editions in your language first.** Choose German, French, Spanish, Italian, Polish,
  Portuguese, Dutch or Swedish (`reading_language`), and LCS looks for editions in it
  before the originals, also when it matches by itself. Where only the original is
  known, you get that. What is matched already stays.
- **A book made of several issues has a chapter for each,** when its pages are named
  after them (`Saga 001-01.jpg`, `Saga 002-01.jpg`) and not only when they are in
  folders.
- **Issues newer than your matching data file get their title and date,** from
  ComicVine. LCS knew which issues they were and left them blank.
- **What LCS tells you through Claude is plainer.** It says when LCS isn't running on
  this Mac, and where in LCS's Settings to put something right.
- **Two folders that are one series can be shown as one.** Pick the other series and
  its comics are listed together, in order, in LCS, SpinRack and every other app. No
  file is moved and each comic keeps its reading place, so taking them apart later gives
  back exactly what you had.
- **Choose the cover of a series** from any of its comics. It stays after a scan, wins
  over the picture in the folder, and shows on every device after the next sync.
- **Stop a scan.** What it found stays, and nothing leaves the library because of it.
  The next scan goes on from there.
- **Scan one comics folder** instead of all of them. LCS still looks at everything when
  a comic is gone or was moved, because only that shows where it went.
- **LCS says when the next scan is,** with quiet hours counted in.
- **Change many series at once.** One publisher, writer, artist or set of genres for all
  the series you picked, in one step, with Undo. Your comic files aren't written.
- **The last fifty changes to matches and details, each with Undo**: what it was, what
  it became, and whether you or LCS did it.
- **What is missing, in one list**: series without a publisher or a year, and comics
  without a number.
- **More to type for a comic**: its cover date, inker, colorist, letterer, cover artist
  and editor. What you type stays after a scan and a new match.
- **Characters and teams that a comic names itself** are shown, not only those of a
  matching data file.
- A comic that got its details written just before LCS was stopped keeps its place, also
  when another comic of exactly its old size came in meanwhile.
  That also goes for a series of one comic.
- **Give a comic or a series a cover of your own,** from any picture. Every iPad and
  other app gets it, it is in the backups, and taking it away brings the usual cover
  back. The comic's file never changes.
- **Coming from YACReader or ComicRack? Bring your reading places.** LCS reads
  YACReader's library or ComicRack's database, shows what it would mark as read or
  begun, and does so after your yes. A newer place in LCS always stays, comics it can't
  place are listed, and the whole step can be undone. The other app's library and your
  comics aren't touched.
- **Open a ComicRack reading list** (.cbl) and see which of its comics you have.
- **Your whole reading history as a table** (`/stats/table`) that opens in Numbers and
  Excel: each time you read, with the day, the pages and the minutes, and every comic
  you finished or began. Comics that left the library are in it too.
- **Your library as a table** (`/library/table`) that opens in Numbers and Excel.
- **"Matched 40 of 130"** while LCS matches a library, and a list of the series you set
  aside, to take one back.
- **Comics that iCloud keeps off your Mac are named, and never downloaded by a
  scan.** LCS lists them, says which folder they are in and what to do in Finder, and
  downloads one when someone opens it. Before, one scan could fetch a whole library.
  Dropbox, OneDrive and Google Drive on a Mac work the same.
- **LCS for Mac comes back by itself after a crash.** Quitting it still quits it.
- **Easier on a Mac's battery and drives.** The scan by the clock waits until the Mac
  is plugged in. While macOS says that nothing changed on its own disks, one scan a day
  is enough, so an external drive nobody reads from can sleep.
- **Time Machine skips covers and unpacked pages,** which LCS makes again by itself.
  The library and its settings are still backed up.
- **A PDF is sharp when you zoom in** (with LCS for Mac that knows how). Its pages were
  drawn once, at 2048 pixels wide. The page you look at up close is now drawn again
  at twice that, and turning pages is as fast as it was.
- **A thick book opens fast the next day too.** LCS measured every page again after
  each start. It keeps the sizes now, and measures only a file that changed.
- **The Docker server runs as you, if you say who that is.** Set `PUID` and `PGID` and
  LCS gives up its full rights at the start; its files are yours, and your comics keep
  their owner. A setup from before goes on as it was until you set them
  ([LCS in Docker](docs/DOCKER.md)).
- **The Docker image stands on Alpine 3.25,** supported until November 2028. The one
  before it gets no more security fixes. Each image now has to open real comics of
  every kind, and update an older library, before it is published.
- **Quiet hours for scans** (`scan_quiet_hours`): choose when a drive may sleep. No
  scan starts then, a drive that is away isn't called broken, and a scan runs right
  after.
- **See and clear the disk space LCS takes** for covers and unpacked pages, and choose
  the most it may be (`/_admin/` → Config, or `/library/storage`).
- **A warning when a device connects over the open internet without https,** with what
  is safer.
- **A link to the code of the very version that runs,** on the status page, and the
  license of everything in the Docker image in one file.
- **Hide a series without touching its files**, for samples, magazines and books that
  aren't comics. It is gone from every shelf, list, search and device, and one list
  has them all to show them again, with their places and collections as they were.
- **Smart lists know four more things**: the series' name, its folder, the type of its
  files (CBR, PDF), and when it was last read.
- **A smart list can take series that fit any of its rules**, not only all of them.
- **A rule that can never work is refused, with the reason.** Letters for a year were
  saved, and the list then stayed empty.
- **Very large libraries are quicker.** With 10,000 series and 200,000 comics a smart
  list takes 0.15 seconds in place of 0.75, the list of all series 0.15 in place of
  1.4, and a device's first sync 3 in place of 8.5.
- **A collection's own order holds.** A series that was added, or hidden, while someone
  sorted a collection keeps its place.
- **A comic you're reading stays readable when its drive goes away.** While you
  read from an external drive or a network share, the server keeps a copy of that
  comic on its own disk, so every page still loads after the drive is unplugged or
  the share drops. Copies are deleted two hours after the last page, never take
  more than 4 GB together (`reading_copies_max_gb`, 0 turns them off), and are
  only made while 5 GB of the disk stays free.
- **Details in comic files are the comic's own.** With writing turned on, each issue
  gets its own writers and artists, not the first issue's, and someone who does two
  jobs is in both fields. The year stays the issue's; the year the series began goes
  into Volume. A credit you type for one issue goes in that file. The note a comic
  carries stays, from a RAR too.
- **See it before it's written.** LCS says how many comics wait to be written, shows
  what would change inside one, old and new, and can write new edits only.
- **A copy of each comic as it was** can be kept before details are first written
  into it (`writeback_originals`), in a hidden folder beside your comics.
- **A match with a ComicVine key is written into the files too** when writing is on,
  as one with a data file was. Writing is off unless you turn it on.
- **A series can't lose its name.** An empty name, or a year such as -5, is refused.
- **Adding or removing a comics folder doesn't interrupt anyone** (with LCS for Mac
  that knows how): the server takes the new list while it runs. A folder that got
  another name, or whose drive did, keeps its comics, places and matches without
  being read again.
- **Smart lists with several names in one rule**: publisher is DC Comics or Marvel
  (`any_of`, with a `|` between the names).
- **How many series a smart list would have**, before it is saved
  (`POST /smart-filters/preview`).
- **A deleted collection or smart list can come back as it was**, with its color,
  its place and its series: the delete answers what `POST /collections/restore` or
  `/smart-filters/restore` takes.
- **It says when someone tries wrong passwords.** After three from one device, or
  when an old iPad keeps using last year's, one line says from which address and
  when, on the server's page and under Needs attention in LCS. Someone who only
  mistypes isn't mentioned.
- **Damage to the library is found the same night.** Before each nightly copy the
  library file is checked, so a damaged one never pushes a good copy out. A
  message then says to restart, which puts the good copy back. A search index that
  is damaged is made again by itself, and no longer costs you the newest changes.
- **Stopping finishes what is being saved.** Told to stop, the server saves what
  devices just sent and leaves the whole library in its one file.
- **A help page after a wrong password.** Close the browser's password box and it
  says where to find the password, not just "unauthorized".
- **Downloads are comics and nothing else.** With the password, the download
  address gave any file in a comics folder: a note, a spreadsheet, a zip that was
  never listed. Now those are not found.
- **Downloads keep their name.** A name with quote marks was cut off, and other
  apps can now read accents and Japanese in it for certain.
- **The open health page keeps your folders to itself.** Without a password it
  told where a comics folder was when its drive was missing. The log says which.
- **Other websites can't read the server's answers.** A header let any site do so.
  No part of LCS or SpinRack needs it. If you made a web page of your own that
  reads LCS from another address, it stops working.
- **A reading list that names a series twice is saved,** with that series once. It
  failed with a server error.
- **The Logs page shows what the server says,** with the reason a scan failed, and
  not only what it was asked.
- **An older LCS leaves a newer library alone.** Go back a version and it says
  which LCS used the library last, and stops without changing anything. How to go
  back is in [docs/GOING-BACK.md](docs/GOING-BACK.md).
- **A second LCS on the same library leaves at once,** before it reads or changes
  anything there. While the server starts, devices hear that it is starting.
- **LCS's log stays small** when the Mac app runs for months: about 8 MB at most.
- **Smart lists: a very long "added in the last … days" works.** 200,000 days listed
  nothing.
- **Built with Go 1.26.12,** with its security fixes, and a WebP or TIFF page made to
  use up the memory is refused.
- `gutter-server -version` says which version it is.
- **More in the catalog for e-readers and other apps.** Next Up has the next issue
  of each series you're reading. Your collections, reading lists and story arcs are
  there, and the library by publisher, writer and year. Search finds single issues:
  try "batman 12".
- **Long series open quickly on an e-reader**: 100 issues at a time. Streamed pages
  come in the width of its screen.
- **An e-reader that was away doesn't undo your place.** KOReader sends its old page
  when it is back online. A newer place stays now, and so does a comic you marked
  unread.
- **KOReader finds a comic after you rename it**, with its newest page.
- **Thorium Reader can open a series.** It took each series with a writer for a book.
- **A guide for makers of reader apps**: [docs/READER-APPS.md](docs/READER-APPS.md).
- **Changes on several devices all last.** Three iPads can each change the same
  queue or reading order, offline too, and every change stays. Before, the last
  one to send its list replaced the others'. A list that was deleted stays
  deleted. This works with every SpinRack there is.
- **Unread stays unread.** A page that another device saved before the comic was
  marked unread, and sent late, no longer brings the old place back.
- **A device with a wrong clock can't block the others.** Places it saved for a
  day in the future are put right, once, when LCS is updated.
- **A reading session counts once** when a device sends it again because it didn't
  hear that it arrived. Ones that were counted twice are taken out.
- **Pages read before a rename still count.** LCS keeps what a renamed comic or
  series was called, for a device that was offline then.
- **Status checks leave your drives alone.** The one SpinRack makes every 30
  seconds no longer looks in the comics folder, and `/healthz` answers within
  about three seconds when a network drive hangs.
- **For the next SpinRack:** `GET /sync?with=moved,bookmarks,lists,restore` also
  gives renamed ids, bookmarks, collections and smart lists with their series, and
  says when the library is an older copy. `POST /bookmarks` takes bookmarks that
  were added or removed. A queue or reading order can be sent with a `base`, what
  it was before the change.
- **New comics show within a minute (Mac app).** macOS tells LCS when something in
  your comics folders changes, and LCS looks right away instead of at the next
  scan. A comic that is still being copied is waited for. Not when scans are set
  to "only when I ask", and not for what another computer puts on a network drive.
- **A guest password.** Someone who signs in with it reads your comics and can't
  change anything: no names, matches, deletions, reading lists or places. They
  don't see your places or history either.
- **Back up and restore.** `-backup <file>` saves the library anywhere, also while
  LCS runs, and `-restore <file>` puts it back, on another computer too. There it
  brings the scan settings along and names the folders to add. No password or
  key is in the file. The
  library it replaces is always kept, and so are newer reading places.
- **Smaller pages on request.** `?width=1200` on a page's address gives it that
  wide, for a slow connection.
- **After going back to a copy of the library** devices get all of it again.
  Before, they kept showing what had changed since the copy. This works too
  when you put the file back yourself.
- **One tap from the server's page to SpinRack.** Open that page in Safari on an
  iPhone or iPad and a bar at its top gets SpinRack from the App Store, or opens it.
- **A faster first scan of a network drive.** With 10,000 comics on a slow drive it
  takes about a third less time: LCS asked the drive for the date of each comic
  more than once.
- **It says why it can't start.** When the server stops by itself, the last line
  of its log is the reason in plain words and what to do: the disk is full, the
  port is taken, a folder can't be opened.
- **The log holds what matters.** The status checks that apps make every few
  seconds are left out, unless one fails.
- **iPads sync with far less data.** Lists and details go out squeezed to every
  app that takes gzip, which all of them do by themselves. The first sync of a
  big library is a small part of what it was, which counts most away from home.
- **A sync in which nothing changed can be under 1 KB.** `GET /sync` always lists
  every series and finished comic, so that a device can drop what is gone. With
  `ids=digest` it sends a short sum of each list instead (`id_digests`), and the
  app asks for the lists only when its own sum differs. Apps that don't ask get
  the lists as before.
- **Reading lists and story arcs keep up with a renamed folder.** After some
  renames an iPad kept a list that pointed at a series that was gone.
- **Reading counts on the day you read.** Pages per day went by London time, so an
  evening in America landed on the next day. A streak is no longer cut in two when
  the clocks change.
- **Impossible reading places are refused** with status 400 and a reason: a page
  below zero, a comic without pages, a session of more than a day or in the
  future. A comic saved as page 0 of 0 showed as finished; those are cleaned up.
- **Long series open at once in other reader apps.** Over OPDS, LCS opened every
  comic of a series to count its pages, and again the next time for a series of
  more than 500. It now uses the count from the scan.
- **Comics you own twice.** The browser page lists comics that are there more than
  once in your folders, with their sizes, so you can clear space yourself. LCS
  deletes nothing.
- **The server's own page shows an address that works.** Opened on the computer
  LCS runs on, it told you to type `localhost` into your iPad. Now it shows the
  computer's address on your network. Its App Store and website links are
  today's too.
- **A better copy shows at once.** Swap a comic for another file of the same name
  and its new pages, previews, cover, page count and title show the next time
  you open it, without a scan and also when the new file has an older date. A
  finished comic stays finished; a reading place past the end of a shorter copy
  becomes its last page.
- **A drive that stops answering says so.** Pages and covers on a network drive
  that hangs used to load forever. Now the answer within 20 seconds is that the
  drive isn't responding, comics on other drives aren't held up, and saved covers
  still show. A drive that is only slow gets all the time it needs.
- **Large downloads finish.** One that took more than five minutes was cut off.
- **Covers of comics with long or Japanese names are saved.** They were made again
  each time they were shown.
- **Half unpacked CBRs are removed** a day after a crash. They filled the disk and
  counted for no limit.
- **More kinds of pages.** Comics scanned as JPEG XL, BMP, TIFF or HEIC open and
  have covers. LCS sends those pages as JPEG, so every device shows them. HEIC,
  and a few rare kinds of TIFF, are turned into JPEG only on a Mac.
- **Pages with an odd name.** Pages ending in `.jfif` or `.jpe` count. When
  nothing in a comic is named like a picture, LCS looks at what the files are.
  Reading places and bookmarks move along when such pages were missing before.
- **Packs of comics.** A CBZ with whole comics in it (CBZ, CBR, CB7 or CBT) opens
  as one comic, with a chapter for each.
- **Upright covers for scrolling comics.** The cover of a long strip is its top,
  in the shape of a cover, and so is its page preview.
- **Giant pictures can't use up the memory.** A page that unpacks to more than
  256 MB isn't opened, and the other pages are. A picture that would take over
  640 MB to decode gets no cover or preview; the page itself is still sent. One
  picture 1 pixel wide and 60,000 tall could stop the server before.
- **A damaged library file no longer stops LCS.** It checks the file at each
  start. When it is damaged, LCS goes back to its newest good copy, brings over
  the reading places it can still read from the damaged file, and scans again.
  The damaged file is always kept, in `db-backups`. The status page and
  `/library/refresh/status` (`notices`) say what happened.
- **A damaged settings file no longer stops LCS.** It starts with the settings
  it can still read and the normal ones for the rest, and keeps a copy of the
  damaged file beside it.
- **A failed scan says that it failed.** It counted as a scan without changes.
  `/library/refresh/status` now has the reason in `last_scan_error`, and
  `last_scan_at` is always a scan that went well, also after a restart.
- **An overdue scan runs soon after a start.** The time was counted from each
  start, so someone who opens LCS for an hour a day never got the daily scan.
- **"Only when I ask" stays.** LCS went back to scanning every 30 minutes after
  a restart.
- **Password guessing is slowed down.** After ten different wrong passwords a
  device has to wait 30 seconds, and longer after each one that follows, up to
  15 minutes (status 429). Other devices, and ones already signed in, don't
  notice. See [Auth](docs/CONFIG.md#auth).
- **A late mark leaves a newer reading place alone.** `PUT` and `DELETE
  /reading/batch` take a `read_at`, when the marks were made. One older than the
  saved place is ignored. Without it they work as before.
- **Exact matches from tagged comics.** ComicTagger, Mylar and similar apps leave
  ComicVine's number in a comic. With a ComicVine key LCS now matches by that
  number, whatever the folder is called. If the comics of a folder don't agree,
  or you typed another year, it asks you. With a ComicVine dump the series the
  numbers belong to is LCS's guess. After this update LCS reads the details of
  every comic once more, in the background.
- **New libraries are looked up faster.** ComicVine's hourly limit counts for each
  kind of request. LCS counted them all together, so lists of issues used up the
  searches. It still stays under every limit, also after a restart.
- **Series without a match are looked up again**, after three weeks and then less
  and less often. One you took a match off, or said has none, is left alone.
- **Titles and dates added later show up.** A series that still comes out is looked
  up again every month. What you typed stays, and a finished series is left alone.
- **The Inbox fills by itself with a ComicVine dump.** LCS matches the whole
  library once with a new file, and after each scan what is new. It only makes
  guesses for you to check: no file is renamed or moved, and nothing you chose
  changes. Titles of new comics in series you confirmed are filled in, too.
- **Accept every likely match at once.** `/review` marks the guesses LCS is
  nearly sure of (`likely`). `POST /review/accept` takes up to 100 of them, only
  as you saw them, and `POST /review/accept/undo` takes them back.
- **Why the Inbox stands still.** `/review` gives `problem` ("key", "limit" or
  "down") and `continues_at`, when LCS tries ComicVine again.
- **"and", "&" and "+" are the same word** when LCS matches: Batman & Robin.
- **More series match by themselves with a key:** one without a year when
  ComicVine has exactly one series by that name with enough issues, and a few
  issues of a series that ComicVine also lists as books. A series that waits in
  the Inbox is looked up again when it gets more comics or a publisher.
- **A dump that is a bit behind still matches.** A series with a few issues more
  than the dump has gets a guess instead of no match.
- **A dump that can't be read is named.** `/admin/match/data` says which file and
  why, and LCS no longer asks for a ComicVine key instead.
- **How far ComicVine lookups have come.** `/enrichment/status` also gives
  `total` and `waiting` series, `problem` ("key" when ComicVine refuses the API
  key, "limit" or "down") and `continues_at` while the lookups are paused.
- **Why a comic isn't in the library.** Ask with a file's path and LCS says why
  it isn't listed, and what to do: wrong kind of file, in a hidden folder, the
  same issue as another file, and so on. It works for a whole folder too. See
  [Why a comic isn't in the library](docs/CONFIG.md#why-a-comic-isnt-in-the-library).
- **Rescan one series.** `POST /library/{id}/refresh` looks only through that
  series' own folders. When something in it was moved or deleted, LCS looks
  through the whole library, so that no reading place or match is lost.
- **Check every page.** On request LCS reads all your comics to the end and names
  the ones with damaged pages, and which pages. It changes nothing, makes way for
  anyone who reads, and can be stopped and go on later. See
  [Checking every page](docs/CONFIG.md#checking-every-page).
- **What a scan found.** `/library/refresh/status` counts the series and comics
  that came and left in the last scan, and gives a reason for each folder that
  had to be skipped.
- **Comics that were cut off open.** A CBZ, CBR or CBT whose download stopped
  halfway shows the pages that arrived in full, and is listed as incomplete
  instead of damaged. Put the complete file in its place and your reading place,
  bookmarks and chapters stay with their pages. LCS never writes to such a file.
- **One damaged page doesn't close a CBR.** The other pages open, and
  `/comics/{id}/info` names the damaged one in `damaged_pages`. In a CBR that is
  packed as one block ("solid") the pages after it are lost as well.
- **A scan waits for files that are still being copied.** It leaves them for the
  next scan, which comes by itself about a minute later, so a comic caught
  halfway no longer shows up as damaged or without a cover.
- **Smart lists find what they should.** "Genre contains Sci" found nothing,
  whatever you had. "Date added" went by the last scan or new cover, so old
  series came back as new; it now goes by the day the series was added. "Writer
  is Tom King" finds the series he wrote with others too, and so does a rule
  about an artist, also when only the match names them. Lists you saved keep
  working, with one change: "Writer is not Tom King" now leaves those series out
  as well. A status typed as "Read" or "In Progress" works.
- **Details from Mylar's series.json.** A folder with one shows its name, year,
  publisher and description without a ComicVine key. What you typed and what a
  match says still come first, and so does the publisher in the comics' own
  tags. The name gets the year behind it, as in "Saga (2012)".
- **Your own cover for a series.** Put a picture called cover, folder or poster
  (.jpg, .jpeg, .png or .webp) in the series' folder and the next scan makes it
  the series' cover. Take it out and the first comic's cover is back.
- **The publisher from the folder above.** Untagged series in a folder called
  Marvel, DC Comics or another publisher LCS knows show that publisher. This is
  only shown, never written into the comics.
- **Undo a rename.** The last batch of new names (one comic, a folder, a file
  name pattern, or organizing the library) can be put back in one go: on the
  admin console's Organize page, or by an app with `POST /renames/undo`. Reading
  places, bookmarks, matches and typed names go along. A name that something else
  has by now is left alone, and you can try that one again. LCS keeps the last 20
  batches.
- **Series in publisher folders can be renamed.** "Marvel/Saga" gets a new folder
  name, file names from your pattern, and organizing, like any other. The series
  in folders inside it keep everything too. A folder you added to LCS yourself, or
  that has one inside it, is never renamed.
- **Bins stay out of the library.** Comics deleted on a Synology, QNAP or Windows
  drive came back as series from its recycle bin. LCS no longer looks into those
  bins, nor into the drives' system folders. A comic put back within 30 days has
  its match and reading place again.
- **New means new to your library.** Series and issues now carry the day LCS
  first saw them, not the age of the file, so an old comic you add today counts
  as added today in "Recently added" and in smart lists. `/sync` and
  `/library/{id}` give it for each issue as `added_at`. A first scan and the
  library you already have stay in the order of their files, so nothing floods
  in after the update. Renamed, moved and returning comics keep their day.
- **Smart lists read what the Library shows.** After a match, a rule about a
  writer or artist goes by the match, as the Library's own filters do, and no
  longer also by the older details in the files.
- **Linked folders are followed.** A series folder that is a link (`ln -s`) is
  listed like any other. Links in a circle end, and a folder is listed once. When
  the drive a link leads to is away, its series stay.
- **A comic is listed once.** With a CBR and a CBZ of the same issue side by side,
  LCS lists the CBZ, and your reading place, match and typed details move on to
  it. Both stay when the CBZ is damaged or misses pages.
- **ZIP and RAR files with pages are comics.** They are listed without renaming
  them. A ZIP of documents stays out.
- **Bills and manuals stay out.** A PDF that is clearly a document isn't listed
  any more, unless you read, matched or named it. When it isn't clear, it stays.
  `list_all_pdfs: true` lists them all again.
- **Keep a folder out of the library.** Put a file named `.lcsignore` in it, and
  the next scan leaves out that folder and all that is in it. Delete the file and
  the series come back, for 30 days with their matches and reading places. See
  [Scanning](docs/CONFIG.md#scanning).
- **A scan reads each folder once**, where it read them twice. That helps most
  with comics on a network share.
- **Bookmarks in a PDF and the contents of an ePUB are its chapters** in
  SpinRack's Chapters. Bookmarks in the comic's own details (ComicInfo.xml) still
  come first. A list with a line for nearly every page is left out.
- **The page marked as front cover is the cover.** Tagging apps can mark one in
  ComicInfo.xml; LCS always took the first page. The order of the pages stays.
  All covers are made once more in the background.
- **Details from MetronInfo.xml.** A comic with that file and no ComicInfo.xml
  shows its title, date, credits and summary. When LCS writes details into such a
  comic, the new ComicInfo.xml keeps what MetronInfo.xml says.
- **Story arcs from the comics themselves.** Two or more comics that name the
  same story arc in their details make a reading order, by the numbers they give,
  else by date. One you made, or one from Mylar or ComicVine, with the same name
  comes first.
- **Folders inside a comic are its chapters.** A volume with its pages in folders
  such as `Chapter 1` and `Chapter 2` lists them by name in SpinRack's Chapters.
  Bookmarks in the comic's own details go first when it has some.
- **The next two pages of a PDF are ready.** LCS draws them while you read, and
  only then: pages someone asks for always go first.
- **Page previews take 500 MB at most.** The small pictures you scroll through
  stayed on the disk for ever. Now those of the comics nobody looked at for
  longest go first, and are made again when you look.
- **Scans are faster.** LCS reads six comics at once in a scan instead of one, so
  a library on a network share or a slow disk is ready about four times sooner.
  With `scan_file_delay_ms` set it still reads one at a time.
- **A scan leaves untagged comics alone.** A series without a writer and a
  publisher had its first comic opened again in every scan. Now that happens
  only when the file changed or couldn't be read.
- **A scan doesn't unpack CBRs.** It takes the cover and the details out, and
  writes no pages to disk. The same goes for CB7 and CBT.
- **Pages come side by side.** Several pages of one comic are read at the same
  time, and LCS reads only the start of each page to learn its size, so opening
  a comic from a slow disk no longer waits for that.
- **Sharper covers.** Covers are 700 pixels wide instead of 300, about 80 KB
  each. The ones you have are shown as they are and made again one by one in the
  background, after this version starts. SpinRack gets the new ones by itself.
- **The front of a wraparound cover.** When the first page is a scan of the back
  and the front together, the cover is the front: the right side, or the left
  for a manga whose details say that it is read from right to left. Books of
  wide pages keep the whole page.
- **A cover for a series whose first comic is damaged.** It comes from the next
  good page, or the next good comic, until you replace the damaged one. A series
  with no readable comic answers 404 for its cover, where it was 500. Its writer,
  artist and publisher also come from the next comic when the first has none.
- **A page named cover goes first.** "cover.jpg" was the last page, because
  pages sort by name and numbers come before letters. Reading places, bookmarks
  and chapter marks move along with the pages, once. A comic already downloaded
  to a device keeps its old order until it is downloaded again.
- **Pictures leave with their comic.** The cover and page pictures of a comic
  that left the library are removed after the next scan, and made again if it
  comes back.
- **A list of the comics that can't be read.** `/library/refresh/status` names
  each one in `unreadable_comics`, with the reason: damaged, locked with a
  password, empty, too large, or packed in a way LCS can't read. A library you
  already have is looked through once, in the background, when this version
  starts. Replace a file and the next scan takes it off the list.
- **A device learns why a comic won't open.** The answer was "internal server
  error" whatever was wrong. Now it has a sentence and a code, also for a drive
  that isn't connected. See
  [When a comic won't open](docs/CONFIG.md#when-a-comic-wont-open). Statuses are
  as before, so older versions of SpinRack go on working.
- **A share inside a comics folder can go away.** When a drive or share was
  mounted on a folder inside your comics folder and disconnected, a scan
  removed its series. They now stay, and `unreadable_folders` names the folder.
  LCS learns about such a share in the first scan that sees it connected.
- **A CBR's pages stay while you read it.** Unpacked pages were cleared to save
  disk space even when the comic was open, so one bigger than the limit was
  unpacked again for every page.
- **CB7 and CBT comics.** Both are listed, with covers, and read like any other
  comic. The next scan adds the ones you already have. With writing to files
  on, they become CBZs, as CBRs do.
- **Comics with the wrong ending open.** Many a `.cbz` is really a RAR or a 7z.
  LCS now looks at what a file is instead of trusting its name.
- **AVIF pages.** Comics whose pages are AVIF pictures had no pages and no
  cover. A comic that had AVIF pages among JPEG ones gets more pages, so a
  reading place in it can be a few pages off, once. Nothing to install: the
  decoder for the covers (libavif and dav1d) is part of the server.
- **Titles, summaries and dates from your files.** What the ComicInfo.xml in
  each comic says shows right after the first scan, with no key and no
  look-up. A match wins over the file, and what you typed wins over both. A
  file you tag later is read again on the next scan. A library you already
  have is read in the background when this version starts. Files are only
  read, never changed.
- **Details in more files are read.** A ComicInfo.xml saved as Latin 1,
  Windows 1252, UTF 16 and other text encodings now shows its title, writer
  and the rest. One field that makes no sense, such as a year of "2016?" or a
  bare "&", no longer hides the others.
- **Writing details into files keeps what's there.** With writing turned on,
  a comic whose details can't be read in full is left alone, with the reason
  in `writeback_error`; it used to lose all it had. Only the fields LCS sets
  change: page notes (kinds, sizes, bookmarks) and everything else stay
  character for character. An issue also keeps its own year, writer and
  artist, where the series' used to be written over them.
- **New issues of a matched series get their details.** With a ComicVine key,
  a series is looked up again when a comic lands in it. When ComicVine doesn't
  have the issue yet, LCS asks again after 1, 2, 4 and 8 days. The match, the
  other issues and what you typed stay as they are. Issues added before this
  version are looked up once.
- **A device keeps the name it gave.** `/devices/seen` showed SpinRack's user
  agent instead of its name after any request that didn't carry
  `X-Device-Name`. LCS uses the list to show which iPads have connected.
- **LCS has an id of its own.** `/healthz` and `/sync` give it as `server_id`.
  It stays the same at a new address, so SpinRack can tell that it's the same
  LCS and keep its downloads.
- **Pick the right series yourself, with just a ComicVine key.** The series
  LCS isn't sure of were kept where nothing could show them unless you had a
  ComicVine dump. Now `/review` lists them with the volumes they could be, a
  match can be replaced (`"replace": true`), taken off or undone, and
  `GET /review/{id}` says what a series is matched to. Files and reading
  progress stay as they are, and so do details you typed in. The choices for a
  series come likeliest first, by name, year and how many of its issues each
  has, and `likely` marks the first when it's clearly ahead.
- **Annuals are part of their series.** `Batman Annual (2016)` beside
  `Batman (2016)`, or an `Annuals` folder inside it, now shows in that series,
  after the regular issues, instead of as a series of its own. LCS puts them
  together on the next scan when it's sure which series they belong to, and
  you can undo it or choose yourself. "Next issue" in SpinRack opens an annual
  when it came out, or where you say. Files, matches and reading progress stay
  as they are, and a queue or collection that held the annuals holds the
  series. See [Annuals](README.md#annuals). When you pick a Comic Vine volume
  of annuals for a folder of annuals, its files now match by number too.
- **Folders named in Japanese, Chinese, Korean, Cyrillic and other scripts are
  series of their own.** They all landed in one series, and so did `ナルト (2002)`
  and `ワンピース (2002)`. The next scan takes them apart. Reading progress stays
  with each comic; comics that leave a series are matched again.
- **Comic ePUBs.** ePUBs whose pages are pictures, as manga shops sell them,
  are listed with covers and read like any other comic, right to left when the
  book says so. Novels and copy-locked ePUBs are left out. See
  [ePUBs](docs/CONFIG.md#epubs) for the limits.
- **PDF comics.** PDFs in a series folder are listed, with covers, and read
  like any other comic in SpinRack and over OPDS. The next scan adds the ones
  you already have, except where the same comic is there as a CBZ or CBR. See
  [PDFs](docs/CONFIG.md#pdfs) for the limits. Nothing to install: the PDF
  engine (PDFium) is part of the server.
- **Let an AI app suggest what to read next.** `-mcp` starts LCS as a
  helper that answers an AI app (such as Claude) over standard input and
  output, using your reading history from another LCS server. It changes
  only two things, each behind its own switch in the LCS Mac app: it can
  add a series to a queue, and save a match for a series that needs one.
  Saving a match rewrites the series' files if that server writes metadata
  into files. It ends when the app closes it. It needs no config file, database or port.
  The LCS Mac app starts it and sets `LCS_READING_URL` (the server's
  address) and `LCS_READING_PASSWORD` itself; you only set them to run it by
  hand.
- **Start with some comics folders offline.** `-offline <path>` (repeat for
  each folder, alongside `-bookmark`) names a folder whose drive or share is
  away. The server starts and scans the other folders, and keeps the offline
  folder's series, matches and reading progress. Its pages answer 404 until
  the server is started without the flag for that folder.

- **Libraries laid out for Kavita.** Volume and Specials folders inside a
  series folder (`Naruto/Volume 1`, `Naruto/v02`, `Naruto/Specials`) are now
  one series, in reading order: volumes, then loose chapters, then specials.
  Before, each folder was a series of its own. A folder with a year in its
  name (`Batman/Batman Vol. 2 (2011)`) is still its own series. Nothing on disk moves. The next scan joins folders you already
  had, and reading progress, bookmarks, queues, collections and matches stay.
  Folders matched to different books, or with details you typed in for just
  one of them, stay apart: change the match and scan again to join them. A
  series spread over several folders can't be renamed or organized yet.
- **More styles of file names are read.** Underscores or dots for spaces
  (`wolverine_002`, `Saga.001.2012.Digital`), a year or a full date after the
  number (`Batman 025 2017`), volume and chapter together (`Naruto v01 c003`)
  and European albums (`Asterix T01`). Numbers that were read wrong are put
  right once, when this version starts. A number you typed stays, and so do
  your series, matches and reading places.
- **No more series called "TPB", "Issues" or "2016".** They are named after the
  folder above: "Batman (TPB)", matched as collected editions, and "Batman
  (2016)". `Batman/Issues` and `Batman/Digital` join "Batman".
- **More volume folders join their series.** Band 2, Tomo 1, Libro 2, T01,
  Book 3 and Chapter 5 do what Volume 1 did. One you matched to another book, or
  named yourself, stays apart.
- **Unusual issue numbers.** -1, ½ and 1,000,000 are kept and sorted right, and
  so are the letters of 1A, 4AU and 18.HU. Variants without an issue of their own
  on ComicVine take the details of the plain number.
- **Japanese, Chinese and Korean volumes.** `第01巻`, `第12卷` and `5권` are volumes 1,
  12 and 5, and `第003話` is chapter 3.
- **The number in a comic's details goes first.** When ComicInfo.xml says 5 and
  the file is called 001, the comic is number 5. A number you typed still wins,
  and details that were copied from one comic to the next don't count. After
  this update LCS reads the details of every comic once more, in the background.
- **Search without accents.** "asterix" finds "Astérix", and "lodz" finds "Łódź",
  in LCS's own search, OPDS and Claude. The same goes for matching, where
  "Œdipus" is "Oedipus" now, and "Sandman, The" is "The Sandman".
- **One spelling for a publisher.** Viz Media and VIZ Media are "Viz", Titan is
  "Titan Comics", Oni is "Oni Press", and so on for some thirty publishers, so
  that each has one section and one filter in LCS and in SpinRack 1.3. An older
  SpinRack is sent the name it had before, because it locks series by that. A
  smart list saved with another spelling keeps working.
- **Who is reading what.** `GET /now` tells LCS's menu bar which comic and page
  each device is on, how many series each folder has, the newest ones, and the
  pages read on each of the last seven days. It goes by the pages a device
  saves, so a comic read in SpinRack's private reading isn't in it.
- **Exact copies are listed once.** "Saga 001 copy", "Saga 001 2" and
  "Saga 001 (1)" don't show beside "Saga 001" when they are the same file to the
  byte. A reading place, bookmarks and details that a copy had move to the comic.
  No file is deleted, and `/library/why` says of a copy what it is one of.
- **Specials show in their series.** "Giant-Size X-Men", "Batman 80-Page Giant"
  and "Superman Special" are listed in X-Men, Batman and Superman, as annuals
  are, when it's clear which run they belong to. You can take them out, and a
  scan leaves that as it is.
- **Manga opens from right to left.** A comic whose ComicInfo.xml says
  `YesAndRightToLeft` opens that way in LCS and SpinRack, whatever kind of file
  it is. Only ePUBs did. A direction you picked for a series stays.

### Fixed

- **When LCS may not write in its own folder, it says so,** and which folder. In Docker it
  said only to restart the computer.
- **A folder called "New" goes by its comics, also when they change.** When its
  comics got their series' name at the very moment LCS was asking ComicVine, LCS
  could still match the folder to a series called "New".
- **Docker no longer calls a working server broken** when it has another port than 8081
  in `config.yaml`. Its health check now asks on the port the server really has.
- **The Homebrew and CasaOS listings are at 0.2.0.** They were still at 0.1.0.
- **Half-written copies of comics no longer stay behind** in your comics folders, hidden
  and taking space, when LCS was stopped while it wrote details into a comic. LCS
  deletes only a file it made itself, a day old, when every page in it is in the comic
  beside it too. Any other stays.
- **The database inside LCS is a newer one** (SQLite 3.55). Old
  libraries open as they are, and an LCS with the one before can still read them.
- **A series was listed twice** when one comics folder has a shortcut into another one,
  and that one was offline or not being scanned.
- **A series that can't be looked up waits in the Inbox and says why.** After five
  errors it counted as still being looked up for good. LCS also tries it again at
  every start and every few weeks (`reason` in `GET /review`).
- **More names match without asking.** "2000AD" is 2000 AD and "X23" is X-23,
  "Spiderman (2016)" is known for Spider-Man, and "[2016]", "(2016-)" and "v2016" in
  a folder's name are the year it began, like "(2016)". A test of 200 names counts
  how many match by themselves: `go test ./enrichment -run TestTwoHundredNames -v`.
- **A new number brings its own title.** Changing a comic from 12 to 13 left it with
  the title, story and date of 12. What someone typed stays.
- **Story text without the table of covers.** Many ComicVine summaries end with a list
  of covers and who drew them, which ran on behind the story as loose words.
- **Searching a matching data file finds the same with and without "The".**
- **A matching data file no longer guesses the German edition.** For a folder with
  the year that a translation began, it guessed that one ("Absolute Superman (2025)").
  Editions in another language are only guessed when nothing else fits, or when the
  comics are one.
- **Two writers in one box are two people** on the creators list, also those typed
  before the last version.
- **An answer from ComicVine that was cut off on disk is asked for again**, and is
  saved in one step.
- **A match run without a matching data file is refused.** `POST /admin/match/run`
  with only a ComicVine key ended the whole server. LCS and SpinRack never ask for
  it; a script could.
- **A match isn't confirmed while the matching data file can't be read**, such as
  when its drive is away. The series was marked as matched with no title, date or
  writer. Now LCS says so and nothing changes.
- **A folder added on the browser page works at once.** Its comics were listed, but
  no page opened until a restart.
- **A scan's log keeps its newest lines.** With more than 100 series, the last line
  and late warnings were thrown away.
- **Finder aliases to comics folders are followed** on a Mac, as links are. Its
  series stay when the drive that the alias leads to is away.
- **Other websites can't show LCS inside a page of theirs**, where a hidden button
  could change your library.
- **A scan no longer drops a series' comics while LCS is busy.** When a scan, the
  reading of details and the ComicVine lookups saved something at the same moment,
  one of them could fail with "database is locked". Now they wait for each other.
- **Typing a writer changes only the writer.** Someone who wrote and drew a series
  stays as its artist, and colorists, letterers and the rest stay too. The same
  goes for the artist.
- **Genres you typed stay as you typed them.** The Grand Comics Database no longer
  adds its own.
- **Undo forgets a wrong pick.** The Inbox offered the series you had just rejected
  as LCS's own guess. Now the guess from before the pick is back, and so is what
  LCS thought of each issue.
- **Series with common names can be matched.** ComicVine knows 72 series named
  just "Batman", and LCS looked at 30 of what it found, so DC's of 2016 was
  never offered. It now looks at 100, for the same one lookup. When you search
  yourself, a year at the end works too: "Batman 2016". A series already in
  the Inbox keeps its old choices until you search there.
- **The year in a folder's name decides more often.** `Batman (2011)` with all
  its issues went to the Inbox because of longer reprints that began in 2012.
- **More issue numbers are read from file names.** `Wolverine 1 of 4.cbz` is
  issue 1, `Batman 024 Every Epilogue Part 2.cbz` is 24, and collected volumes
  (`Saga Vol 1`, `Saga v02`) have their number right after the scan. The list
  and the matcher now read names the same way. Numbers you have stay.
- **More series are matched without asking you.** Annuals, specials, collected
  editions and second copies no longer count as issues when LCS weighs a match,
  so 22 issues and an annual match a series of 22. An edition in another
  language is no rival: Saga matches with Urban Comics' French one around,
  unless your files' names or details say yours is foreign. `Amazing Spider Man
  (2018)` matches The Amazing Spider-Man. When two could still be meant, the
  series goes to the Inbox as before. One already there keeps waiting for you.
- **Typing one detail doesn't stop matching.** After you typed a publisher or a
  writer, a series was never looked up again and its issues got no titles. Now
  it is, and what you typed stays. A year you typed goes before the one in the
  folder's name. Series that older versions gave up on are looked up once this
  version starts.
- **An annual isn't issue 1.** With a ComicVine key, Nightwing Annual 1 got the
  title, date and summary of Nightwing 1, also as the only comic in its folder.
  Specials did too. Wrong details from before are taken off.
- **A genre typed twice is saved once.** The server failed on it, and everything
  a device still had to send waited behind that forever.
- **A series has the year in its folder's name.** `Batman (2016)` had no year,
  so the year filter missed it, unless its comics or a match gave one.
- **Series names without download tags.** `Saga_(2012)_(Digital)_(Zone-Empire)`
  shows as "Saga (2012)". Folders on disk and names you typed stay.
- **One folder per issue is one series.** `Saga 001 (2012)` and
  `Saga 002 (2012)` were two series. The next scan joins them, and reading
  places, bookmarks, matches and typed details stay. Folders that you matched
  to different books or edited stay apart.
- **LCS says why it counts fewer series than folders.** The status page, the
  log and `/library/refresh/status` (`tucked_annuals`) give the number of
  annual folders that are shown inside other series.
- **Fix only the capitals of a name.** Making `batman` into `Batman` was refused
  on a Mac, because its disk said that name was taken. It works now for a
  comic, a series' folder and a rename template.
- **A series name you typed stays when its folder is renamed**, in LCS or by an
  organize. It was replaced by the folder's new name.
- **A comic can't be renamed out of the library.** A name that starts with a dot
  makes a file hidden, and the next scan dropped the comic. Such a name is
  refused, with the reason.
- **A rename that is cut off is made good.** When LCS or the computer stopped
  between the disk and the library, the comic came back as a new one without its
  reading place. LCS now writes down each rename first, and finishes it at the
  next start.
- **A typed ending is understood.** "Saga 001.cbz" became "Saga 001.cbz.cbz".
- **No names a network drive can't store.** File name patterns and organizing
  replace signs such as `:` and `?` ("Batman: Year One" is "Batman - Year One").
  A name you type with one is refused, with the reason. So are names Windows keeps
  for itself, and folders that end with a dot.
- **A comic is checked before it replaces the old one.** With writing on, LCS
  reads the comic with its new details back and compares every page. When
  something is off, or another app changed the comic meanwhile, the original stays
  as it was. A comment in the file is kept too.
- **A full disk or a read-only folder is named** when a rename can't be done.
- **Renaming waits for a scan.** A scan that was going on took the renamed comic
  or series for one that was gone. A rename now waits up to 12 seconds for it,
  and is then refused with nothing changed (503, "LCS is scanning your
  comics"). A scan waits for a rename in the same way.
- **Names with accents survive another disk.** `Astérix` can be stored in two
  ways that look the same, and a copy to another disk or a network share can
  change which. Every such comic then counted as new, without its reading
  progress, match and details. Now both ways are the same name, so all of it
  stays, and a comic that is there in both ways is listed once.
- **Issues are in number order.** A series was listed by file name, so an odd
  name (`Absolute Batman #11.cbz`, `AbsBat-15.cbz`) came first or last. Now
  number 11 comes after 10, whatever the file is called, and a number you type
  in moves the comic right away. Libraries you already have are put in order
  when this version starts. Files numbered as a reading list
  (`01 - Avengers 25.cbz`) keep that order.
- **Titles with a number in them.** `100 Bullets 001.cbz` and `52 001.cbz` had
  no issue number. They are number 1 now, also in a library you already have.
  Numbers that were there stay as they are.
- **A folder that mixes series is taken apart.** A download folder with Batman
  and Saga in it was one series. The next scan makes one series per title, by
  file names and ComicInfo.xml, and matches of single issues, typed details,
  reading places and bookmarks stay with each comic. A folder you matched or
  edited as a whole stays one series. See
  [How folders become series](README.md#how-folders-become-series).
- **A series over two comics folders is one series.** With issues 1 to 50 in one
  comics folder and 51 up in a folder of the same name in another, only half
  was listed. When one of the drives is away, the series stays as it is.
- **Covers load small from the first time.** The first request for a cover got
  the comic's whole first page, often 50 times larger. Now the first and every
  later one get the same small picture.
- **LCS lets go of your drive.** Every comic that was opened, also just for its
  cover, stayed open, so its drive couldn't be ejected. A comic is now closed
  two minutes after its last page, at most eight stay open, and covers leave
  none open.
- **Tagging a comic later works.** When a file's details change, the next scan
  takes over the writer, artist, publisher, year and genres (from a series'
  first comic) and the issue number (when the file's name has none). What you
  typed in stays, and a match still wins. Typed genres now also stay when a
  comic is added to the series.
- **A comic that was away for a scan keeps its match and typed details**, for
  example while a cloud was syncing. LCS keeps them for 30 days and puts them
  back when the file is at its place again.
- **Turning a CBR into a CBZ never costs you a page.** With writing to files on,
  LCS makes a CBZ of a CBR and deletes the CBR. It could write pages it had
  unpacked from an earlier file of that name, and it left out pictures it
  doesn't show, such as AVIF. It now reads the file itself and brings
  everything in it along. A CBR that is damaged, or that it can't read in full,
  stays as it is, and the match page says why.
- **Every page shows, whatever a comic's details say.** A `ComicInfo.xml` with
  too low a page count hid the last pages, and one with too high a count added
  empty ones. LCS counts the pictures now, and writes that number when it
  writes details.
- **Renaming a comic's file keeps everything.** Its match, typed details,
  reading progress and bookmarks were lost when you renamed it in Finder. The
  next scan now knows it by its size, also when you moved it to another series,
  renamed all of a folder's files or gave one the name another had. LCS notes
  the sizes on its first scan after this update, so a comic renamed before that
  scan isn't recognized yet.
- **A CBR replaced by a better scan shows the new pages.** The old ones stayed
  as long as they were unpacked. Clearing old unpacked pages no longer gets in
  the way of a comic that is being opened, either.
- An annual in the folder of a regular series no longer gets the title and
  date of the regular issue with its number from ComicVine.
- **A comic recovers after a page fails to load.** When a drive or share
  dropped for a moment, an open comic's pages kept failing until LCS was
  restarted. Now LCS opens the comic again for the next page.
- **Loose comics are listed.** A comics folder with the files right in it gave
  an empty library. They are now grouped into series by their names. See
  [How folders become series](README.md#how-folders-become-series).
- **Damaged comics don't end a scan.** Five in a row did, and no series after
  them ever showed. LCS now checks whether the drive still reads the file. If it
  does, only that comic is damaged, and the scan log names it. A drive that
  goes away still removes nothing.
- **One folder that can't be read doesn't stop the others.** Its series are
  kept, the other folders are scanned, and the scan log and
  `/library/refresh/status` (`unreadable_folders`) name it.
- **A comics folder inside another one loses nothing.** Adding `Comics/DC`
  beside `Comics` made its series vanish and come back without their reading
  progress. Series, matches and progress now stay when either folder is added
  or removed.
- **RAR 5 comics open.** CBR files made by today's WinRAR were listed without a
  cover and couldn't be read. Password-protected ones and ones split over
  several files still can't be; the log says why.
- **Comics with two dots in a row in the name open**, such as
  `What If... 001.cbz`.
- **The junk files Macs hide in a zip are no longer pages.** A comic zipped in
  Finder showed twice as many pages, half of them broken. Reading progress,
  bookmarks and chapter marks in those comics move to the right page at the
  next start.
- **An update keeps a copy of your library first.** The first start of a new
  version copies `gutter.db` to `db-backups` beside it, with the date in the
  name, before it changes anything. The last three are kept. See
  [Going back to an older version](docs/CONFIG.md#going-back-to-an-older-version).
- **Renaming or moving a series folder keeps everything.** Its match, typed
  details, reading progress and lists were lost, because LCS took it for a new
  series. The next scan now knows it by its comics: files of the same sizes. LCS notes the sizes on its first scan after this update, so a folder
  renamed before that scan isn't recognized yet.
- **Taking a comics folder out and putting it back keeps everything.** What a
  series had is kept for 30 days after it leaves the library: matches, typed
  details and annual choices. It comes back when the same folder does, also
  under another path, or as part of the folder above it.
- **A copy of the library every night.** `db-backups` beside `gutter.db` gets a
  dated, checked copy each night, and the last seven are kept. The copies made
  before updates are counted apart. See [Backups](docs/CONFIG.md#backups).
- **Starting while a share is away removes nothing.** A share that had left an
  empty folder behind before LCS started had its series deleted by the next
  scan. If you really emptied a comics folder, take it out of LCS to remove its
  series.
- **A web page can't change your library.** A page on another site, open in a
  browser that had logged in to LCS, could mark comics read or delete
  collections when LCS was reached over plain `http`, and any page could with
  `GUTTER_AUTH=off`. Both are refused now. Apps aren't affected.
- **A series isn't matched to another of the same name without asking.** With a
  ComicVine key, LCS could take the 1988 Wolverine for the 2003 one, or a
  foreign edition for the original, because the right one was an issue short.
  It now matches by itself only when nothing else of that name could be meant,
  and leaves the rest for you to choose. Folders of collected editions are left
  too: Vol. 2 was given issue 2's title. Matches you already have don't change.
- **Matching carries on after an outage.** Five tries with no internet, with
  ComicVine down or with the hour's requests used up gave a series up until the
  next restart. Those no longer count, and it tries again within about an hour.
- **A comic whose `ComicInfo.xml` can't be read opens.** SpinRack said it had no
  pages.
- **Two library folders that each hold, say, `Batman (2016)`.** The library
  lists one of them, but renaming it, and opening its comics, went to whichever
  folder came first. Both now use the one it lists.
- Picking another series than the guess in Review kept the guess's issue
  titles and dates, and a file whose contents ComicVine knew couldn't be put in
  another series at all.
- The ComicVine worker could replace a match you had confirmed with its own
  guess, and gave up for good on a series after five failed lookups. It now
  uses the year in a folder's name (`Batman (2016)`) to tell series of one name
  apart, leaves your matches alone, waits when the key is refused or the hour's
  lookups are used up, and tries again after a restart.
- Picking a match in Review saves that match or nothing. The server could
  confirm another series than the one picked, or a Grand Comics Database
  series that has none of the issues.
- A scan no longer removes the series of a share that unmounted while the
  server was running and left an empty folder behind. A drive plugged back in
  is recognized by the series on it and scans as normal.

### Renamed

- **Gutter Server is now LCS: Local Comic Server.** The status page, the
  admin console, the OPDS catalog title, the browser sign-in prompt and the
  docs say LCS. Nothing you set up changes: the Docker image
  (`ghcr.io/rthaines211/gutter-server`), the Homebrew formula
  (`gutter-server`), the binary, `config.yaml`, the database file and every
  `GUTTER_*` variable keep their names. A browser may ask for the password
  once, because the sign-in prompt's name changed. KOReader now shows
  progress from the app as coming from "SpinRack".

### Corrected

- The list of iPad readers for the catalog names only apps whose makers say they open one.
  Chunky's doesn't.

### Gone

- **The older Mac app** (`macapp/`), a menu bar item around this server. LCS for Mac
  takes its place, and brings over its folder, port and password when it first starts. The
  old code is in [v0.2.0](https://github.com/rthaines211/local-comic-server/tree/v0.2.0).

## v0.2.0

Upgrading from v0.1.0 needs no config changes. See [Upgrading](#upgrading-from-v010) below.

### New

- **OPDS catalog** at `/opds/`, with OPDS-PSE page streaming. KOReader,
  Panels, Chunky and other OPDS readers can browse, search, download and
  stream your library with your Gutter password. (#2)
- **KOReader sync server** at `/kosync`. Point KOReader's progress sync at it
  and your place carries between KOReader and the Gutter app, in both
  directions. Setup: [docs/OPDS-KOREADER.md](docs/OPDS-KOREADER.md). (#2)
- **Get the app** block on the status page (`GET /`): an App Store link and a
  QR code, so people you share the server with can find the reader. (#6)
- **Reading orders you make yourself**: `PUT /arcs/{id}` and
  `DELETE /arcs/{id}` save your own reading orders, which reach the app
  through `/sync` like imported story arcs. Imported arcs can't be changed
  this way (409). (#8)

### Fixed

- **Bookmarks now save.** v0.1.0 rejected the app's bookmark payload, so
  bookmarks were never stored and progress saves failed while a bookmark was
  set on that issue. (#5)
- **Pages show in the right order.** Pages inside a CBZ/CBR were served in
  raw byte order, so `page10.jpg` came before `page2.jpg`. They now follow
  natural, case-insensitive order, the same rule the app uses for files it
  imports. Your reading progress, bookmarks and chapter marks move with the
  pages, so nobody loses their place (see below). (#7)

## Upgrading from v0.1.0

1. Back up `/data` (`./data` next to your `compose.yaml`). Either stop the
   container and copy the folder, or snapshot it while it runs:

   ```sh
   VOLUME=$PWD/data scripts/gutter-db-backup.sh
   ```

2. Pull and restart:

   ```sh
   docker compose pull && docker compose up -d
   ```

   The compose file uses `latest`. To pin this release instead, set the
   image to `ghcr.io/rthaines211/gutter-server:0.2.0`.

3. Check the version on the status page (`http://<host>:8081`) reads
   0.2.0.

### What happens on the first start

- **A one-time page-order pass runs in the background.** It only opens
  comics that have saved progress, bookmarks or chapter marks, reads their
  page names (not the images), and moves each saved page number to that
  page's new position. Comics that were already in the right order are left
  alone, and finished comics stay finished. The log shows
  `page order: remapped N comics` when it's done. If your library folder
  isn't mounted or a file can't be read, it logs that and tries again on the
  next start.
- **CBR files that were already unpacked are unpacked again** the next time
  they're opened, so their pages use the new order. The first open of each
  CBR after the upgrade is a little slower.
- **New tables for KOReader sync** are created the first time KOReader
  connects. Nothing to do if you don't use it.

### Comics downloaded to the app

Only comics whose page files were named out of order are affected (in one
4,700-issue library, 17 were). If you downloaded one of those to your iPad or
iPhone before upgrading, its pages stay in the old order on the device while
your saved page moves to the new order. Delete the download and download it
again.

### Going back to v0.1.0

Set the image to `ghcr.io/rthaines211/gutter-server:0.1.0` and restore the
`/data` backup from step 1. Running v0.1.0 on a database that v0.2.0 has
already opened puts saved pages back on the old order for the affected
comics, so restore the backup rather than just switching the image.

## v0.1.0

First public release: Docker image on GHCR, password auth, compose file,
first-run library scan.
