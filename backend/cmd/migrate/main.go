package main

import (
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
)

func main() {
	if err := run(os.Args[1:], os.Getenv("DATABASE_URL_UNPOOLED")); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(args []string, databaseURL string) error {
	if len(args) != 1 || (args[0] != "up" && args[0] != "down") {
		return errors.New("usage: go run ./cmd/migrate <up|down>")
	}
	if databaseURL == "" {
		return errors.New("DATABASE_URL_UNPOOLED is required")
	}

	migrations, err := migrate.New("file://migrations", databaseURL)
	if err != nil {
		return errors.New("initialize PostgreSQL migration runner failed")
	}

	var migrationErr error
	if args[0] == "up" {
		migrationErr = migrations.Up()
	} else {
		migrationErr = migrations.Steps(-1)
	}

	sourceErr, databaseErr := migrations.Close()
	if migrationErr != nil && !errors.Is(migrationErr, migrate.ErrNoChange) {
		return fmt.Errorf("run migrations %s failed (%T)", args[0], migrationErr)
	}
	if sourceErr != nil || databaseErr != nil {
		return errors.New("close migration runner failed")
	}

	return nil
}
