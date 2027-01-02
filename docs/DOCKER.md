# LCS in Docker

[Quick start](../README.md#quick-start) has the first steps. Every setting is in
[CONFIG.md](CONFIG.md).

## When something is wrong

`docker compose logs --tail 20` shows what LCS said last. A start that failed ends with
`stopped because:` and the reason.

| What you see | What to do |
|---|---|
| `address already in use`, or `port is already allocated` | Another program has port 8081. Change the **first** number: `ports: ["9000:8081"]`, and use 9000 in the address. |
| The page opens on the server and not on the iPad | `localhost` is only that computer. Use its address on your network: `http://192.168.1.20:8081`. |
| `Restarting` again and again, "The server has no password yet" | Put a word of your own in `GUTTER_PASSWORD`, not `change-me`. |
| No series at all, and no error | The first half of the comics line names a folder that isn't there, so Docker made an empty one. Capitals count. `docker compose exec gutter ls /comics` shows what LCS sees. |
| "LCS isn't allowed to read /comics" | `PUID` and `PGID` name someone who may not open it. Run `id` as the owner of the comics and [use those numbers](#run-as-your-own-user). |
| "LCS isn't allowed to change its own files" | The `data` folder belongs to another user. Use `PUID` and `PGID` instead of `user:`, or `sudo chown -R 1000:1000 data` with your numbers. |
| After an update LCS is new and empty | It was started from another folder, and made a new `data` there. Go to the folder with your old `data` and start it there. |
| The comics are on a USB drive or NAS, and after a restart none open | Docker started before the drive was there. Connect the drive, then `docker compose restart`. |

After a change in `compose.yaml`: `docker compose up -d`.

## Run as your own user

LCS starts with full rights in its container. Name a user and it gives those up
before it opens anything, and its files belong to that user:

```yaml
environment:
  PUID: 1000
  PGID: 1000
```

1. Run `id` on the computer that holds the comics. It prints your `uid` and `gid`.
2. Put those in `PUID` and `PGID`. On Unraid they are 99 and 100.
3. `docker compose up -d`.

That user needs to be able to read your comics, and to change them when LCS writes
details into them (`GUTTER_WRITEBACK`). The log says so when it can't.

**You have LCS already?** Nothing changes until you set them. Once you do, the
next start gives everything LCS keeps in `/data` to that user, once: library,
covers, copies and settings. It never changes the owner of a comic. Without `PGID` the group has
the same number as the user. Take both out again and LCS runs as before.

- `user: "1000:1000"` in the compose file works too. Docker then starts LCS as that
  user, `PUID` isn't used, and you give the data folder to that user yourself.
- With `cap_drop: [ALL]`, `PUID` needs `cap_add: [CHOWN, SETUID, SETGID, DAC_OVERRIDE]`.
  `user:` needs none.

## Another port

To reach LCS on another port, change the first number in the compose file:
`ports: ["9000:8081"]`. That is all most people need.

With `network_mode: host` the server itself has to move: put `port: 9000` in
`data/config.yaml` and restart. Docker's own health check follows it. In a compose
file of your own, the same check is:

```yaml
healthcheck:
  test: ["CMD", "gutter", "-config", "/data/config.yaml", "-health"]
```

## Time zone

Quiet hours and nightly copies go by the container's clock, which is UTC unless you
say otherwise: `TZ: Europe/Amsterdam`.

## Back up

While it runs, from the folder with your compose file:

```sh
docker compose exec gutter gutter -config /data/config.yaml -backup /data/my-library.db
```

It also works during a scan. Copy `my-library.db` from the data folder to another
disk, or have LCS do that each night: [Copies on another
disk](CONFIG.md#copies-on-another-disk). [Backups](CONFIG.md#backups) says what is in it and how to go back to it.

## Update

```sh
docker compose pull && docker compose up -d
```

Do it in the folder with your `compose.yaml`: your library is in `data` beside it. Your
library, places and settings stay. The library from before is kept in
`data/db-backups`; [Going back](GOING-BACK.md) says how to use it.

## Two names, one image

`ghcr.io/rthaines211/gutter-server` and `ghcr.io/rthaines211/lcs` are the same image.
Either works, and both get every version after 0.2.0. Have you got the first one? Leave it:
it stays. If you change it, your library stays too, because that is in your data folder.

## Licenses

Everything in the image that others made is listed with its license in one file:

```sh
docker compose exec gutter cat /usr/share/licenses/gutter/LICENSES.txt
```

The status page links to the code of the version that runs.

## For who builds the image

- The base is Alpine 3.25, supported until November 1, 2028
  ([dates](https://alpinelinux.org/releases/)). To move on, change it in both
  `FROM` lines of the `Dockerfile`, to the same version. `tesseract-ocr` comes from
  Alpine's community packages, so take a version whose community packages are still
  supported too.
- `docker build --build-arg VERSION=dev --build-arg COMMIT=$(git rev-parse HEAD) -t lcs .`
- `scripts/check-docker.sh lcs` tries it: real pages and covers of every kind of
  comic, the password, the user, an update and the licenses. The second argument is an
  older image to update from. A release isn't published when this fails.
