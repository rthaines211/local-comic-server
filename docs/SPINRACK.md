# SpinRack and an updated LCS

Someone who updates LCS keeps the SpinRack they have. So each release of LCS is
tried with the code of the SpinRack that is in the App Store: its own requests,
its own copy of the library, its waiting page turns and its downloads, first
against the older server, then against the newer one on the same library.

Tried on 2026-12-31 with SpinRack 1.2 (commit fc2bc8d), on Linux:

| From | To | Comics, reading places, lists lost |
|---|---|---|
| 1.2.0 | 1.3.0 (559d58d) | none |
| 1.2.0 | newest (roadmap-next) | none |
| 1.3.0 | newest | none |
| 0.2.0 | 1.3.0, newest | none |
| 0.1.0 | newest | none |

A page turned while the server was away arrived after each update.

This isn't an iPad: nothing was tapped, and downloads went through the app's own
code without iOS's background downloads.

## What was asked

63 kinds of request. All were answered the same way as by the older server, or
with more (numbers, years and publishers that were missing).

- **Library**: `/library` in 7 orders, `/library/{id}`, `/facets/…` (4), `/browse`, `/search`, `/sync`, `/library/refresh` and its status, covers of series and comics
- **Reading**: `/comics/{id}/info`, `/manifest`, `/pages/{n}`, `/thumbnail`, `/reading`, `/reading/{id}`, `/reading/batch`, `/reading/sessions`, `/stats/summary`, `/stats/history`, page flags, balloons, chapters
- **Lists**: collections, queues, story arcs, smart lists
- **Matching**: `/review`, search, confirm, don't match, pick a match, `/creators`
- **Changes**: details of a comic and a series, renaming a comic and a folder, rename templates, settings
- **Wrong password**: refused with 401

## Differences, all meant

- Batman Annual is listed inside Batman, not as a series of its own.
- Volume folders of one series are one series.
- Pages that aren't pages (a Mac's hidden files) are gone, and `cover.jpg` comes
  first. The saved place moves along with its picture.
- A series that is already confirmed isn't matched again by an older app (409).

## Known, and left

- A comic with `cover.jpg` at its end that was downloaded *before* the update keeps
  its old order on the iPad, so its place there can be one page off until it is
  downloaded again.
- `/creators/lookup` fails in this test with old and new alike: the tiny matching
  file made for it has no people in it.
- SpinRack 1.2's `search` can't read `/search`. Nothing in the app calls it.

## Trying it again

For a new version of LCS or SpinRack (6 seconds, and it needs Flutter):

```
git -C ../spinrack worktree add /tmp/spinrack-1.2 fc2bc8d
(cd /tmp/spinrack-1.2 && flutter pub get)
go build -o /tmp/newer .                   # and the older one from its own commit
scripts/spinrack/run.sh /tmp/spinrack-1.2 /tmp/older /tmp/newer 1.2.0
```

It lists every answer that isn't the same and every request, and fails when the
app's copy of the library lost a comic, a place or a list. Read the list: whether a
difference is meant is for a person to say.

## Adding a released version

`internal/wholeserver` updates a small library of every released version on each
change (`TestUpdatesLoseNothing`). After a release, add its library, made by the
released program:

```
OLD_SERVER=/tmp/released OLD_VERSION=1.4.0 go test ./internal/wholeserver -run MakeOldLibrary
```

## A guest code

`guest_code_test.dart` lends one collection and uses the code with the app's own code:
connecting, the library, a page, a cover, a download, a page turn that stays on the
device, and the end. It passed on 2027-01-01 with SpinRack 1.0.8, 1.2.0 and the newest
(roadmap-next), on Linux. No iPad was used and no code was scanned.

```
cp scripts/spinrack/guest_code_test.dart /tmp/spinrack-1.2/test/
(cd /tmp/spinrack-1.2 && LIBRARY=$(mktemp -d) SERVER=/tmp/newer \
  TESTDATA=<this repo>/server/testdata flutter test --no-pub test/guest_code_test.dart)
```
