# LCS on Windows

There is no LCS for Windows. Someone with a Windows PC can run LCS in Docker
([DOCKER.md](DOCKER.md)), which wasn't tried by us. This page is for whoever works on it.

## What works

- The server builds on Windows, and its tests compile there. It needs a C compiler
  (`gcc` from MinGW). The `windows` job in `.github/workflows/ci.yml` does both for every
  change, scans a small library and opens a page.
- A library has the same ids as on a Mac. A comic's id is its path with "/", also where
  Windows writes `Saga\001.cbz` (`store.PathToID`, `server/same_ids_test.go`).
- What each system does its own way is in one place: `internal/system`.

To build it on Linux:

```sh
apt-get install gcc-mingw-w64-x86-64
GOOS=windows CGO_ENABLED=1 CC=x86_64-w64-mingw32-gcc go build -o lcs.exe .
```

## What has to be done before anyone can have it

Names that Windows forbids are no problem: LCS never makes one, for network drives.

1. **An open comic can't be replaced, renamed or deleted on Windows.** LCS keeps comics
   open for quick pages, so renaming, details in files and conversion fail. It has to let
   go of a comic before it changes one.
2. **A full disk** has another error there, so LCS gives a less clear message.
3. **The settings file holds passwords**, and Windows has other rules for who can read it.
4. **Stopping.** Windows has no "please stop" for a program without a window.
5. **An app around it,** with an installer, updates and a signature.

Until then a test that fails on Windows isn't a fault of the change that is being made.
