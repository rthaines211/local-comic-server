#!/bin/sh
#
# compare-libraries.sh <before> <after>
#
# Compares two copies of a library file (gutter.db) and names every series that is in one
# and not in the other, and where its comics went:
#
#   missing    none of its comics are in the other library
#   joined     its comics are in another series there
#   in part    some of its comics are, and the others are gone
#   tucked in  in both, but shown inside another series there (annuals)
#
# It only looks. It works on copies of its own, so that the files you name, and a server
# that is using one, notice nothing. Needs sqlite3, which every Mac has.
# It ends with 0 when no series is missing, 1 when one is, 2 when it can't compare.
set -eu
[ $# -eq 2 ] || { echo "Use: $0 <library before> <library after>" >&2; exit 2; }
command -v sqlite3 >/dev/null || { echo "This needs sqlite3." >&2; exit 2; }
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
take() { # <file> <name>
	[ -f "$1" ] || { echo "There is no file $1" >&2; exit 2; }
	cp "$1" "$T/$2.db"
	[ ! -f "$1-wal" ] || cp "$1-wal" "$T/$2.db-wal" # what a running server hasn't put away yet
	sqlite3 "$T/$2.db" 'SELECT count(*) FROM series, issues WHERE 0' >/dev/null 2>&1 ||
		{ echo "$1 isn't an LCS library" >&2; exit 2; }
	# Older libraries know of no annuals.
	sqlite3 "$T/$2.db" 'CREATE TABLE IF NOT EXISTS series_annuals (annual_id TEXT PRIMARY KEY, parent_id TEXT);'
}
take "$1" before
take "$2" after

sqlite3 "$T/before.db" >"$T/report" <<SQL
ATTACH '$T/after.db' AS b;
.mode list
.separator ''

-- What became of each series that isn't in the other library.
CREATE TEMP VIEW went AS
SELECT 'before' AS side, s.id, s.name, s.folder_path AS folder,
       (SELECT count(*) FROM main.issues i WHERE i.series_id = s.id) AS had,
       (SELECT count(*) FROM main.issues i JOIN b.issues j ON j.id = i.id WHERE i.series_id = s.id) AS kept,
       (SELECT group_concat(DISTINCT t.name) FROM main.issues i JOIN b.issues j ON j.id = i.id
          JOIN b.series t ON t.id = j.series_id WHERE i.series_id = s.id) AS into_name,
       (SELECT min(t.folder_path) FROM b.series t WHERE t.name = s.name COLLATE NOCASE) AS twin
  FROM main.series s WHERE s.id NOT IN (SELECT id FROM b.series)
UNION ALL
SELECT 'after', s.id, s.name, s.folder_path,
       (SELECT count(*) FROM b.issues i WHERE i.series_id = s.id),
       (SELECT count(*) FROM b.issues i JOIN main.issues j ON j.id = i.id WHERE i.series_id = s.id),
       (SELECT group_concat(DISTINCT t.name) FROM b.issues i JOIN main.issues j ON j.id = i.id
          JOIN main.series t ON t.id = j.series_id WHERE i.series_id = s.id),
       (SELECT min(t.folder_path) FROM main.series t WHERE t.name = s.name COLLATE NOCASE)
  FROM b.series s WHERE s.id NOT IN (SELECT id FROM main.series);

SELECT 'Before: ', (SELECT count(*) FROM main.series), ' series, ', (SELECT count(*) FROM main.issues), ' comics';
SELECT 'After:  ', (SELECT count(*) FROM b.series), ' series, ', (SELECT count(*) FROM b.issues), ' comics';

SELECT char(10), 'Only in the library before';
SELECT CASE
         WHEN kept = had AND had > 0 THEN '  joined     ' || name || ': all ' || had || ' in ' || into_name
         WHEN kept > 0 THEN '  in part    ' || name || ': ' || kept || ' of ' || had || ' in ' || into_name || ', the others are gone'
         ELSE '  missing    ' || name || ': ' || had || CASE had WHEN 1 THEN ' comic, ' ELSE ' comics, ' END || folder ||
              coalesce('. The same name is in ' || twin, '')
       END
  FROM went WHERE side = 'before' ORDER BY kept > 0, name COLLATE NOCASE;
SELECT '  none' WHERE NOT EXISTS (SELECT 1 FROM went WHERE side = 'before');

SELECT char(10), 'Only in the library after';
SELECT CASE
         WHEN kept > 0 THEN '  split off  ' || name || ': ' || kept || ' of ' || had || ' were in ' || into_name
         ELSE '  new        ' || name || ': ' || had || CASE had WHEN 1 THEN ' comic, ' ELSE ' comics, ' END || folder ||
              coalesce('. The same name was in ' || twin, '')
       END
  FROM went WHERE side = 'after' ORDER BY kept > 0, name COLLATE NOCASE;
SELECT '  none' WHERE NOT EXISTS (SELECT 1 FROM went WHERE side = 'after');

CREATE TEMP VIEW tucked AS
SELECT s.name, p.name AS parent FROM b.series_annuals a
  JOIN b.series s ON s.id = a.annual_id JOIN b.series p ON p.id = a.parent_id
  JOIN main.series m ON m.id = s.id
 WHERE NOT EXISTS (SELECT 1 FROM main.series_annuals o WHERE o.annual_id = a.annual_id AND o.parent_id = a.parent_id);
SELECT char(10), 'In both, and shown inside another series now';
SELECT '  tucked in  ', name, ': in ', parent FROM tucked ORDER BY name COLLATE NOCASE;
SELECT '  none' WHERE NOT EXISTS (SELECT 1 FROM tucked);

-- A series that stays can still have lost comics.
CREATE TEMP VIEW fewer AS
SELECT s.name, count(*) AS gone FROM main.issues i JOIN main.series s ON s.id = i.series_id
 WHERE s.id IN (SELECT id FROM b.series) AND i.id NOT IN (SELECT id FROM b.issues) GROUP BY s.id;
SELECT char(10), 'In both, with comics that are gone';
SELECT '  ', name, ': ', gone FROM fewer ORDER BY name COLLATE NOCASE;
SELECT '  none' WHERE NOT EXISTS (SELECT 1 FROM fewer);
SQL
cat "$T/report"
! grep -q '^  missing  \|^  in part  ' "$T/report"
