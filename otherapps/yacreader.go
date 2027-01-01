package otherapps

import (
	"database/sql"
	"net/url"
	"strconv"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// Hashed is how many bytes of a file's start Comic.Hash is the SHA-1 of. In its
// database the size of the file follows that, in digits.
const Hashed = 512 << 10

const sha1Hex = 40

func readYACReader(file string) (*Library, error) {
	// The file is a copy, so nothing else writes to it.
	db, err := sql.Open("sqlite3", "file:"+(&url.URL{Path: file}).EscapedPath()+"?mode=ro&immutable=1")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	has := map[string]bool{}
	rows, err := db.Query(`SELECT name FROM pragma_table_info('comic_info') UNION SELECT 'comic.' || name FROM pragma_table_info('comic')`)
	if err != nil {
		return nil, damaged
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, damaged
		}
		has[name] = true
	}
	if rows.Err() != nil {
		return nil, damaged
	}
	if !has["comic.path"] || !has["comic.comicInfoId"] || !has["read"] {
		return nil, Problem("This is a database, but not a YACReader library. Choose library.ydb from the .yacreaderlibrary folder.")
	}
	// Columns came with newer versions. Any value may be empty.
	col := func(name string) string {
		if !has[name] {
			return "''"
		}
		return "COALESCE(CAST(i." + name + " AS TEXT), '')"
	}
	lib := &Library{App: YACReader}
	if err := db.QueryRow(`SELECT COUNT(*) FROM comic`).Scan(&lib.All); err != nil {
		return nil, damaged
	}
	read, err := db.Query(`SELECT COALESCE(c.path, ''), ` + strings.Join([]string{col("read"), col("currentPage"), col("numPages"),
		col("lastTimeOpened"), col("hash"), col("series"), col("number"), col("comicVineID")}, ", ") + `
		FROM comic c JOIN comic_info i ON i.id = c.comicInfoId`)
	if err != nil {
		return nil, damaged
	}
	defer read.Close()
	for read.Next() {
		var c Comic
		var isRead, page, pages, at, vine string
		if err := read.Scan(&c.Path, &isRead, &page, &pages, &at, &c.Hash, &c.Series, &c.Number, &vine); err != nil {
			return nil, damaged
		}
		c.Path = strings.TrimPrefix(slashes(c.Path), "/")
		c.Read = isRead == "1" || isRead == "true"
		// Its pages count from 1, and one that was never opened is at 1 too.
		c.Page, _ = strconv.Atoi(page)
		c.Page = max(c.Page-1, 0)
		c.Pages, _ = strconv.Atoi(pages)
		c.Pages = max(c.Pages, 0)
		c.VineID, _ = strconv.Atoi(strings.TrimSpace(vine))
		if s, _ := strconv.ParseInt(at, 10, 64); s > 0 {
			c.At = sensible(time.Unix(s, 0))
		}
		if len(c.Hash) > sha1Hex {
			c.Size, _ = strconv.ParseInt(c.Hash[sha1Hex:], 10, 64)
			c.Hash = strings.ToLower(c.Hash[:sha1Hex])
		} else {
			c.Hash = ""
		}
		if c.Path != "" && (c.Read || c.Page > 0) {
			lib.Comics = append(lib.Comics, c)
		}
	}
	if read.Err() != nil {
		return nil, damaged
	}
	return lib, nil
}

const damaged = Problem("This YACReader library is damaged or cut off. Close YACReader and copy it again.")
