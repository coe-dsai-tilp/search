// Command indexer fills the search database. It runs on its own, not on every
// search:
//
//	indexer settings [FILE]      store Core's settings of the Runs
//	indexer lessons FILE...      index the lessons of a Run revision
//
// SEARCH_DATABASE_URL is a login that is a member of search_worker. OLLAMA_URL is
// the server of the language model, by default the one on this computer. CORE_URL is
// the API of Core, and CORE_TOKEN the credential of search there. Only "settings"
// with a FILE does without them.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5"

	"github.com/coe-dsai-tilp/search/embed"
)

const usage = `usage:
  indexer settings [FILE]               store Core's settings of the runs
  indexer lessons [-replace] FILE...    index the lessons of a run revision
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "indexer:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("no command\n" + usage)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	replace := flags.Bool("replace", false, "index again, even if it is done")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	files := flags.Args()

	switch {
	case args[0] == "settings" && len(files) < 2:
		return settings(ctx, files)
	case args[0] == "lessons" && len(files) > 0:
		return lessons(ctx, files, *replace)
	}
	return errors.New("not a command\n" + usage)
}

func connect(ctx context.Context) (*pgx.Conn, error) {
	url := os.Getenv("SEARCH_DATABASE_URL")
	if url == "" {
		return nil, errors.New("SEARCH_DATABASE_URL is not set")
	}
	return pgx.Connect(ctx, url)
}

// settings takes them from the file, or from Core if there is none.
func settings(ctx context.Context, files []string) error {
	var f SettingsFile
	var err error
	if len(files) == 0 {
		f, err = fetchSettings(ctx, os.Getenv("CORE_URL"), os.Getenv("CORE_TOKEN"))
	} else if err = readFile(files[0], &f); err == nil {
		if err = f.check(); err != nil {
			err = fmt.Errorf("%s: %w", files[0], err)
		}
	}
	if err != nil {
		return err
	}
	db, err := connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close(context.WithoutCancel(ctx))
	n, err := putSettings(ctx, db, f)
	if err != nil {
		return err
	}
	fmt.Printf("settings of %d runs stored, %d older than what is there\n", n, len(f.Runs)-n)
	return nil
}

func lessons(ctx context.Context, files []string, replace bool) error {
	// All files are read first, so a mistake in one stops before any is stored.
	all := make([]Lessons, len(files))
	for i, file := range files {
		if err := readFile(file, &all[i]); err != nil {
			return err
		}
		notes, err := all[i].readFiles(ctx, filepath.Dir(file))
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		for _, n := range notes {
			fmt.Printf("%s: %s\n", file, n)
		}
		if err := all[i].check(); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		s, err := fetchLessons(ctx, os.Getenv("CORE_URL"), os.Getenv("CORE_TOKEN"), all[i].RunID)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		left, err := all[i].useCore(s)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if len(left) > 0 {
			fmt.Printf("%s: no text for %s, so search will not find them\n", file, strings.Join(left, ", "))
		}
	}
	model := embed.New(os.Getenv("OLLAMA_URL"))
	if err := model.Check(ctx); err != nil {
		return err
	}
	db, err := connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close(context.WithoutCancel(ctx))
	for i, l := range all {
		n, done, err := indexLessons(ctx, db, model, l, replace)
		if err != nil {
			return fmt.Errorf("%s: %w", files[i], err)
		}
		if !done {
			fmt.Printf("%s: indexed already\n", files[i])
			continue
		}
		fmt.Printf("%s: %d lessons, %d chunks\n", files[i], len(l.Items), n)
	}
	return nil
}
