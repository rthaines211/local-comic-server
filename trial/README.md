# A trial LCS server

A library of ten old newspaper comics that anyone may read, and nobody can change. For
people who want to try LCS in SpinRack before they install anything, and for Apple's
reviewers.

**Nothing of this is online.** Where it runs, and whether, is for the owner of LCS to
decide.

## Start it at home

You need Docker, `curl` and `zip`.

```sh
git clone https://github.com/rthaines211/local-comic-server
local-comic-server/trial/start.sh
```

It fetches the comics from Wikimedia Commons one page at a time, which takes a while the
first time, and then says where to look. In SpinRack: **Add server** → **LCS**, the address
(`http://<this computer's address>:8082`) and the password `free-old-comics`.

- **Stop it:** `trial/start.sh --stop`. The comics stay in `trial/library`.
- **Another port or password:** `LCS_TRIAL_PORT=9000 LCS_TRIAL_PASSWORD=word trial/start.sh`.

## What is in it

| Comic | By | Printed |
|---|---|---|
| Little Nemo in Slumberland | Winsor McCay | 1905 |
| Little Sammy Sneeze | Winsor McCay | 1905 |
| Dream of the Rarebit Fiend | Winsor McCay | 1905 |
| Krazy Kat | George Herriman | 1916 |
| Buster Brown | Richard F. Outcault | 1903 to 1904 |
| Happy Hooligan | Frederick Burr Opper | 1905 to 1929 |
| The Katzenjammer Kids | Rudolph Dirks and Harold Knerr | 1897 to 1922 |
| Foxy Grandpa | Carl E. Schultze | 1903 to 1906 |
| Mutt and Jeff | Bud Fisher | 1922 to 1926 |
| Bringing Up Father | George McManus | 1915 to 1925 |

- **Free to use in the United States:** each page was printed before 1931, and Commons
  marks each file as public domain. In other countries it can depend on when the artist died.
- **Picked by eye:** every page was looked at, because strips of that time are often cruel
  about people. Those pages were left out. Look at a new page before you add it to `comics.tsv`.
- **Checked:** `comics.tsv` has the fingerprint of each page. One that was changed on
  Commons since is left out, and `start.sh` says which.
- **Their details** (title, date, artist, newspaper, what it is) are in the files, so
  nothing has to be looked up, and no key is needed.

## What visitors can do

Read and download. Every change is refused, also with the password, and LCS keeps nothing
about who came ([Look only](../docs/CONFIG.md#look-only)). Their own places stay on their device.

## Putting it online

| | |
|---|---|
| **A small rented server** | About €6 a month: Hetzner's CX23 at €5.49, and €0.50 for its address, without tax (prices of December 2026, from [CostGoat](https://costgoat.com/pricing/hetzner); in October these were sold out at times). 40 GB and 20 TB of traffic are more than enough. |
| **A name** | Nothing extra under a domain you have, such as `try.example.com`. |
| **https** | Free with [Caddy](https://caddyserver.com) in front: `try.example.com { reverse_proxy localhost:8082 }`. |

Use the server for this alone, with no comics of your own on it. Close port 8082 to the
outside, so that everyone comes through https.
