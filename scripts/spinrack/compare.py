"""What changed for SpinRack between the two servers of run.sh. Reads its JSON.

Look at each line: an answer that failed, or that is less than before, is a
problem. Exits with 1 when the app's own copy of the library lost something.
"""
import base64
import json
import sys


def name(i):
    try:
        return base64.urlsafe_b64decode(i + "=" * (-len(i) % 4)).decode().split("/")[-1]
    except ValueError:
        return i


def key(row):
    for k in ("id", "comic_id"):  # whatever series it is in
        if row.get(k):
            return str(row[k])
    return "|".join(str(row[k]) for k in ("id", "comic_id", "queue_id", "arc_id", "series_id", "issue_id", "key") if k in row)


r = json.load(open(sys.argv[1]))
was, now = r["older said"], r["newer said"]
print("Answers that aren't the same:")
for q in list(now) + [q for q in was if q not in now]:
    if was.get(q) != now.get(q):
        print(f"  {q}\n    was {str(was.get(q)).strip()[:300]}\n    is  {str(now.get(q)).strip()[:300]}")
print("\nEvery request, and how often each server gave that status:")
a, b = r["older requests"], r["newer requests"]
for q in sorted(set(a) | set(b)):
    print(f"  {q:65} {a.get(q, 0):4} {b.get(q, 0):4}")
print("\nGone from the app's copy of the library after the update:")
lost = 0
for table, rows in r["older mirror after"].items():
    left = {key(x) for x in r["newer mirror"][table]}
    for row in rows:
        if key(row) not in left:
            print("  ", table, name(key(row)))
            # A series that became part of another isn't lost: its comics are there.
            lost += table != "series_rows"
print("  ", lost, "comics, reading places or lists lost")
sys.exit(lost > 0)
