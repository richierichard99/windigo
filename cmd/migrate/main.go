// Temporary stand-in migrator for the Taskfile: applies the embedded schema
// migrations to a SQLite file. Once the API exists it takes over migration at
// open (tdrs/03 §1: one migrator — the API), and this command goes away.
package main

import (
	"context"
	"flag"
	"log"

	"windigo/internal/db"
)

func main() {
	path := flag.String("db", "data/dev.db", "path to the SQLite database file")
	flag.Parse()

	d, err := db.Open(*path)
	if err != nil {
		log.Fatalf("open %s: %v", *path, err)
	}
	defer func() { _ = d.Close() }()

	if err := db.Migrate(context.Background(), d); err != nil {
		log.Fatalf("migrate %s: %v", *path, err)
	}
}
