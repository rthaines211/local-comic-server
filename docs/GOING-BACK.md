# Going back to an older LCS

The first time a new LCS starts, it copies the library before it changes
anything: `gutter-before-update-<date>.db` in the folder `db-backups`, beside
`gutter.db`. The last three copies are kept. With it you can go back.

## On a Mac

1. On LCS's **Server** page, press **Stop**. (If it runs, a restore starts it
   again, and the newer LCS updates the library once more.)
2. In **Settings → Advanced**, press **Restore…**, leave "Keep newer reading
   places" ticked, and pick the newest `gutter-before-update-…` file. The file
   window opens on the right folder.
3. When it says "Restored", quit LCS. Don't press Start.
4. Put the older LCS in the Applications folder in place of the newer one, and
   open it. Older versions are on
   [the releases page](https://github.com/rthaines211/spinrack/releases).
5. Say no when it offers the update you came from.

Did you put the older LCS there first? From the first version after 1.3.0 on, it
sees that the library is from a newer one, stops and changes nothing. Then
do step 2 in the older one.

**Don't open a newer library with LCS 1.3.0 or older.** Those don't notice, and can
drop what they don't know: a match, a series of loose comics, or the right page.

## With Docker or the program itself

```sh
docker compose stop
docker compose run --rm gutter -restore /data/db-backups/gutter-before-update-<date>.db
```

Then set the image to the older version (`…/gutter-server:0.2.0`) and
`docker compose up -d`. Use the newer version for the restore: the older ones don't
have it. (`gutter` is the service's name in your compose file.)

## What you keep

- Everything from before the update: matches, lists, reading places, bookmarks,
  history and settings.
- Places you read to after it.
- Not: other changes made since, such as new collections or matches. The library with those is
  kept as `gutter-before-restore-<date>.db`, for when you update again.
- Your comics aren't touched.
- iPads and iPhones that have a key of their own (from a scan code of an LCS after
  1.3.0) can't get into an older one, which knows only the password. Scan its code
  once on each. Their downloads and places stay.

## Practised

On 2026-12-31, on Linux, from the newest server back to 1.3.0, 1.2.0, 1.1.1 and
0.2.0, each with a small library that has some of everything in it. Every table had the same
rows as before the update and every page number its own picture, a place read
since was kept, and updating again after that lost nothing either. To practise again, for a new release:

```sh
OLD_SERVER=/tmp/older OLD_VERSION=1.3.0 go test ./internal/wholeserver -run GoingBack -v
```

Not practised yet: the steps in the Mac app itself.
