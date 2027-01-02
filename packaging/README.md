# Packaging and app catalogs

Listings for the self-hosting app catalogs. Nothing here changes the server.

| Catalog | Files | Status |
|---|---|---|
| Unraid Community Applications | `ca_profile.xml` and `templates/gutter-server.xml` at the repo root | Ready to submit |
| CasaOS / ZimaOS app store | `packaging/casaos/GutterServer/` | Submitted: IceWhaleTech/CasaOS-AppStore PR 1183 |
| Homebrew | `packaging/homebrew/gutter-server.rb` | In the tap `rthaines211/homebrew-tap` |
| Umbrel App Store | `packaging/umbrel/local-comic-server/` | A draft. Passes umbrel-cli 0.6.4, never tried on an Umbrel, not sent |

## After each release

Once the tag is on GitHub and its Docker image is there, one command puts the version in
all three:

```sh
scripts/update-listings.sh 0.3.0 "Comic ePUBs open, and more."
```

It sends nothing. It says at the end where each listing goes. `scripts/update-listings.sh
--check` says which version each one has; the tests fail when they differ.

Homebrew checks the download's fingerprint. GitHub packs the repository's name into that
file, so **renaming the repository breaks the formula** for everyone until this is run
again and the tap is updated. That happened in December 2026.

`packaging/icon.png` (512 px) and `packaging/icon.svg` are the listing icon.

## Names

The server shows as **LCS: Local Comic Server** in every listing. The ids
stay as they were, so existing installs and the CasaOS store submission keep
working: the container and formula name `gutter-server`, the image
`ghcr.io/rthaines211/gutter-server`, the CasaOS id `app.getgutter.server` and
folder `GutterServer`, and the `GUTTER_*` variables. A copy of this folder's
text changes nothing in a store until it is sent there again.

The image has a second name from the first release after 0.2.0 on: each tag also puts it
at `ghcr.io/rthaines211/lcs`, the same image byte for byte. The old name stays, and
every listing keeps it. GitHub makes a new package private, so **once, after that first
release**: open the package `lcs` on GitHub, Package settings, Change visibility, Public.
Until then only the old name can be pulled.

A way to offer the new name in Homebrew too, if wanted:

- Homebrew: add `Aliases/lcs` (a symlink to `../Formula/gutter-server.rb`) in
  the tap, so `brew install rthaines211/tap/lcs` also works.

## Unraid Community Applications

CA reads the repo directly, which is why `ca_profile.xml` (required) and
`templates/` sit at the root next to `LICENSE` (an OSI licence is required).
The template uses `:latest`, so Unraid users get each tagged release.

To submit (after this is merged to `main`, because `TemplateURL` and `Icon`
point at `main`):

1. Make sure GitHub two-factor auth is on (CA policy for authors).
2. Go to https://ca.unraid.net/submit/new, enter this repo, fix anything the
   preview flags, run Validate and Scan, then submit for review.
3. Approved apps show up after the next catalog build.

No Unraid forum support thread is required; `Support` points at GitHub issues.

## CasaOS / ZimaOS app store

The official store is `IceWhaleTech/CasaOS-AppStore` (it also feeds ZimaOS).
To submit, fork it, copy `packaging/casaos/GutterServer/` to
`Apps/GutterServer/`, run `./scripts/build_dist.sh`, and open a PR against
`main` saying it is a new app and how it was tested.

- The image is pinned to one version, so the store needs a pull request after each
  release.
- Category must be one of the store's fixed list; `Media` fits.
- Reviews are slow (months, by the store's own community pages). The BigBear
  store, preinstalled on CasaOS, is a faster second home and takes the same
  compose file in its own layout.

## Umbrel App Store

The store is `getumbrel/umbrel-apps`: one folder per app, here
`packaging/umbrel/local-comic-server/`. It is a draft, written from the store's guide.
Before it can be sent:

1. Put the newest version in both files, and its fingerprint in `docker-compose.yml`
   (the command is there). The store takes no image without one.
2. Run the checker, `npx umbrel-cli@0.6.4 lint local-comic-server`, in a copy of
   `getumbrel/umbrel-apps` with the folder in it. On January 2, 2027 the folder passed by
   itself (version 0.2.0). Look in that copy whether another app has port 8581: the folder
   alone can't tell. Then pick another.
3. Try it on an Umbrel, or its own test computer:
   - the status page opens, and the password Umbrel shows works there and in SpinRack;
   - the folder `comics` in Downloads is there, and you can put comics in it. Docker makes a
     missing folder as root, and then you couldn't;
   - after ten wrong passwords on one device, another device still gets in. Umbrel's proxy
     makes all devices look like one.
4. Open the pull request with the pictures below, and put its address at `submission`.

The pictures go in that pull request, not in the folder (`gallery: []`, as the store asks of a
new app); the store makes its own from them. It also wants the icon, `packaging/icon.svg`.

| | Picture | Shows |
|---|---|---|
| 1 | `docs/images/spinrack-ipad.png` | SpinRack on iPad, with the comic you are reading |
| 2 | `docs/images/lcs-moving.gif` | LCS's shelves and its reader. That is the Mac app: say so, or leave it out |
| 3 | the status page at `/`, 1440 x 900 | What you see in the browser on an Umbrel |

It keeps the image's old name, `gutter-server`: version 0.2.0 has no other.

## Homebrew

homebrew-core needs 75 stars (225 for a self-submitted formula) and a repo
older than 30 days, so the formula goes in a personal tap first:

```sh
brew tap-new rthaines211/homebrew-tap      # creates the tap with bottle CI
cp packaging/homebrew/gutter-server.rb "$(brew --repo rthaines211/tap)/Formula/"
brew install --build-from-source rthaines211/tap/gutter-server
brew test gutter-server && brew audit --strict --new rthaines211/tap/gutter-server
```

Then push the tap to `github.com/rthaines211/homebrew-tap`. Users install with:

```sh
brew install rthaines211/tap/gutter-server
brew services start gutter-server
```
