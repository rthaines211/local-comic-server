# Changelog

## Unreleased

### New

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
