# For makers of reader apps

How an app reads comics from LCS: sign in, list the library, show covers and
pages, and keep the reading place. LCS's own tests run every example here, so
they are what the server does.

There are two ways in:

| | Use it when |
|---|---|
| **OPDS** ([OPDS-KOREADER.md](OPDS-KOREADER.md)) | Your app reads OPDS catalogs already. Point it at `/opds/`. |
| **The addresses below** | You want reading places to go both ways, and a library that works offline. |

Your app needs the server's address, such as `http://192.168.1.20:8081`, and its
password. People find both in LCS.

## 1. Sign in

Send the password with every request, as HTTP Basic. Any username works. There
is no session and no token to keep.

```
Authorization: Basic base64("anyname:the password")
```

- **401** means the password is wrong, or none came along.
- **429** means too many wrong ones. Wait as many seconds as `Retry-After` says.
- With a guest password comics can be read, and any change answers **405**. Keep a
  guest's reading places on the device.
- The password can be a key for one device, which starts with `lcs-`. LCS's scan code
  holds one. Nothing is different for your app, but that a **401** can also mean that
  the owner removed this device: ask for a new code or the password.
- A key can also be a guest code: it opens one collection for a week. Your app needs
  nothing for it. The lists hold only what was lent, anything else answers **404** or
  **403**, changes answer **405**, and after the week everything answers **401**.
- `connect_code` among the `capabilities` below means that the owner can show six digits
  instead. `POST /connect` with `{"code": "123456"}` and no password gives
  `{"key": "lcs-…"}`, once: keep that as the password. **403** says why not, and how
  many tries are left.
- Send `X-Device-ID` (one you make up once and keep) and `X-Device-Name`. The owner
  then sees which device it is. A key works for the first device that uses it.
- The password isn't encrypted on `http://`. Don't try `http://` by yourself when
  someone typed `https://`.

One address needs no password, to see whether LCS is there. The first word is
`ok`, and `capabilities` names what this version can do.

```http
GET /healthz
```

## 2. List the library

Every series:

```http
GET /library
```
```json
[
  {
    "id": "saga",
    "name": "Saga",
    "issue_count": 2,
    "read_count": 0,
    "cover_url": "/library/saga/cover",
    "writer": "Brian K. Vaughan",
    "publisher": "Image Comics",
    "year": 2012,
    "updated_at": "2026-12-31T18:00:00Z"
  }
]
```

It takes `q`, `publisher`, `writer`, `genre`, `status` (`unread`, `in_progress`,
`completed`), and `sort` with `order` (`asc`, `desc`). `status` goes by finished issues: a series with
some finished and some not is `in_progress`.

One series with its issues, in order:

```http
GET /library/saga
```
```json
{
  "id": "saga",
  "issues": [
    {
      "id": "U2FnYS9TYWdhIDAwMS5jYno",
      "name": "Saga 001.cbz",
      "number": "1",
      "cover_url": "/comics/U2FnYS9TYWdhIDAwMS5jYno/cover",
      "status": "unread",
      "current_page": null,
      "total_pages": null
    },
    {
      "id": "U2FnYS9TYWdhIDAwMi5jYno",
      "name": "Saga 002.cbz",
      "number": "2"
    }
  ]
}
```

Search finds series and single issues:

```http
GET /search?q=saga+2
```
```json
{
  "series": [],
  "issues": [
    { "id": "U2FnYS9TYWdhIDAwMi5jYno", "series_id": "saga", "series_name": "Saga", "number": "2" }
  ]
}
```

Good to know:

- An id is text. Don't take it apart: a comic gets a new one when its file is
  renamed.
- `number` is text too: there is a "½" and a "1.MU".
- An annual has `"annual": true` and its number in `annual_number`.
- A series that someone joined with another is listed as one, with the comics of both in
  order. `joined` names the series that are shown inside it, and such a comic has
  `joined_series_id`. Places and links go by the comic's own id, as always.
- Pass over what you don't know. New versions add to these answers.

## 3. Show covers and pages

```http
GET /comics/U2FnYS9TYWdhIDAwMS5jYno/cover
```

```http
GET /comics/U2FnYS9TYWdhIDAwMS5jYno/pages/0
```

**Pages count from 0**, so the last page of three is `/pages/2`. A page after the
end answers 404. The answer is a picture, mostly JPEG, PNG or WebP: go by its
`Content-Type`.

Smaller pages save data and memory. This one is 1000 pixels wide, and a page over
two sheets gets twice that. A page that is no wider than you ask for comes as it
is. 320 is the least.

```http
GET /comics/U2FnYS9TYWdhIDAwMS5jYno/pages/0?width=1000
```

How many pages there are and how large, before you ask for any:

```http
GET /comics/U2FnYS9TYWdhIDAwMS5jYno/manifest
```
```json
{ "pages": [{ "width": 1600, "height": 2400 }, { "width": 1600, "height": 2400 }, { "width": 1600, "height": 2400 }] }
```

For a PDF it also says `"zoom": 2`: `/pages/0?zoom=2` is that page drawn twice as
large, for someone who looks at it up close.

The comic's own file, for reading offline. Parts of it can be asked for with
`Range`, so a download that broke off can go on.

```http
GET /comics/U2FnYS9TYWdhIDAwMS5jYno/download
```

Covers and pages have an `ETag`. Send it back as `If-None-Match`, and what hasn't
changed answers 304 with nothing in it.

## 4. Keep the reading place

Save it on a page turn, or when the comic is closed. `read_at` is when the page
was read, in milliseconds since 1970.

```http
PUT /reading/U2FnYS9TYWdhIDAwMS5jYno
{ "current_page": 1, "total_pages": 3, "read_at": 1767200000000 }
```
```json
{ "status": "ok" }
```

- `current_page` counts from 0, like the pages.
- **Finished** is `current_page` equal to `total_pages`: 3 of 3 here.
- Always send `read_at`. A place saved offline can then be sent days later. If the
  comic was read further on another device since, the answer is **409**: keep the
  server's place and drop yours.

```http 409
PUT /reading/U2FnYS9TYWdhIDAwMS5jYno
{ "current_page": 0, "total_pages": 3, "read_at": 1767100000000 }
```

What is being read, on any device:

```http
GET /reading
```
```json
{
  "in_progress": [
    { "comic_id": "U2FnYS9TYWdhIDAwMS5jYno", "series_id": "saga", "current_page": 1, "total_pages": 3, "updated_at": "2026-12-31T18:00:00Z" }
  ]
}
```

Several at once, such as a whole series marked as read:

```http
PUT /reading/batch
{
  "read_at": 1767200005000,
  "items": [{ "comic_id": "U2FnYS9TYWdhIDAwMi5jYno", "current_page": 3, "total_pages": 3 }]
}
```

Unread again. Don't save page 0 for that: it means that someone is on the first
page.

```http
DELETE /reading/batch
{ "comic_ids": ["U2FnYS9TYWdhIDAwMi5jYno"], "read_at": 1767200009000 }
```

### Right to left, and stars

What the reader chose for a series. Send only what was changed, with when in `at`. The
answer is what holds now, also when something newer was there already.

```http
PUT /library/saga/reading
{ "direction": "rtl", "stars": 4, "at": 1767200000000 }
```
```json
{ "series_id": "saga", "direction": "rtl", "stars": 4 }
```

- `direction` is `rtl`, `ltr` or empty for the comic's own. A comic's
  `/comics/{id}/info` has it in `reading_direction`, so reading it there is enough.
- `stars` is 1 to 5, and 0 takes them away.
- One comic: `PUT /ratings/{comic id}` with `{"stars": 4, "rated_at": ...}`. **409** means
  that a newer one is there.
- `GET /sync?with=reading` has both, in `series_reading` and `ratings`, as far as they
  changed since. Asking for the first time beside a copy you have already? Add
  `reading_since=0`.

What a new device starts with is at `GET /settings/starting`, and `GET /settings` gives
it by itself to a device that LCS hasn't seen before.

## 5. Keep a copy of the library

For an app that works offline. The first time, `since` is 0 and everything comes.
After that, send the `server_time` of the last answer, and only what changed comes.

```http
GET /sync?since=0
```
```json
{
  "server_id": "4799e80435b995749d31b5fdc4ad076b",
  "server_time": 1798742516243,
  "series": [{ "id": "saga", "name": "Saga", "issues": [{ "id": "U2FnYS9TYWdhIDAwMS5jYno" }] }],
  "progress": [{ "comic_id": "U2FnYS9TYWdhIDAwMS5jYno", "current_page": 1, "total_pages": 3 }],
  "series_ids": ["saga"],
  "progress_ids": ["U2FnYS9TYWdhIDAwMS5jYno"]
}
```

1. Put `series` and `progress` over what you have.
2. Remove the series that aren't in `series_ids`, and the places that aren't in
   `progress_ids`. Those two are always complete.
3. If `server_id` isn't the one you know, it is another library. Start again with
   `since=0`.

Send the places you saved offline before you ask.

### Hear of new comics at once

`GET /library/events` stays open and says each time the library changed, within a
few seconds (server-sent events). Use it while your app is on screen, when
`/healthz` has `library_events` among its `capabilities`.

```
event: library
data: {"version":"1798761600-212"}
```

- One line comes as soon as you connect. Keep the `version` and sync when the next
  one is another. Coming back after a while is no different.
- What changed isn't in it: ask `/sync`. Reading places aren't told of.
- A line that starts with `:` comes every 20 seconds and says nothing. Without any
  for a minute, connect again: after 1 second, then 2, 4 and so on up to a minute.
- **404** means an older LCS. Don't ask again until the app is opened anew.

## When something is wrong

Nearly every error is JSON with a sentence to show:

```http 404
GET /library/nothing-like-it
```
```json
{ "error": "series not found" }
```

A comic on a drive that is away answers 404 as well, with `"code": "drive_away"`.
Say so, and keep the comic in the list. A **503** is worth another try: the drive
is there and doesn't answer.
