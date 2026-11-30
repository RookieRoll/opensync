// Command lockprobe measures how two processes contend for the same SQLite file
// with the pragmas the service uses. It is a test helper, not part of the product.
//
//	lockprobe hold  -db <path> -ms 3000   takes a write transaction and holds it
//	lockprobe wait  -db <path> -busy 5000 writes once, reporting how long it waited
package main

import (
	"database/sql"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

func open(path string, busyMS int) (*sql.DB, error) {
	params := url.Values{}
	params.Set("_pragma", fmt.Sprintf("busy_timeout(%d)", busyMS))
	dsn := "file:" + filepath.ToSlash(path) + "?" + params.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func main() {
	mode := flag.String("mode", "wait", "hold | wait")
	dbPath := flag.String("db", "taoSync.db", "database path")
	busy := flag.Int("busy", 5000, "busy_timeout milliseconds")
	holdMS := flag.Int("ms", 3000, "milliseconds to hold the write lock")
	flag.Parse()

	db, err := open(*dbPath, *busy)
	if err != nil {
		fmt.Println("open:", err)
		os.Exit(1)
	}
	defer db.Close()

	switch *mode {
	case "hold":
		tx, err := db.Begin()
		if err != nil {
			fmt.Println("begin:", err)
			os.Exit(1)
		}
		if _, err := tx.Exec("update probe set note='held' where id=1"); err != nil {
			fmt.Println("update:", err)
			tx.Rollback()
			os.Exit(1)
		}
		fmt.Printf("holding write lock for %dms\n", *holdMS)
		time.Sleep(time.Duration(*holdMS) * time.Millisecond)
		if err := tx.Commit(); err != nil {
			fmt.Println("commit:", err)
			os.Exit(1)
		}
		fmt.Println("released")
	case "wait":
		start := time.Now()
		_, err := db.Exec("insert into probe(note) values('waiter')", nil)
		waited := time.Since(start)
		if err != nil {
			fmt.Printf("waited_ms=%d error=%v\n", waited.Milliseconds(), err)
			os.Exit(2)
		}
		fmt.Printf("waited_ms=%d write succeeded\n", waited.Milliseconds())
	default:
		fmt.Println("unknown mode", *mode)
		os.Exit(1)
	}
}
