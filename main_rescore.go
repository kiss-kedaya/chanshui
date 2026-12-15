package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/kiss-kedaya/chanshui/internal/api"
	"github.com/kiss-kedaya/chanshui/internal/history"
)

type rescoreFlags struct {
	enabled          *bool
	mode             *string
	apply            *bool
	limit            *int
	reportID         *string
	sinceID          *int64
	untilID          *int64
	chunk            *int
	out              *string
	statuses         *string
	legacySingleTrap *bool
}

// runRescoreCommand executes the historical rescore CLI and exits. Without
// -rescore-apply it is a dry run; history.Open still applies idempotent schema
// migrations, so point dry runs at a copy of the production database.
func runRescoreCommand(dbPath string, f rescoreFlags) int {
	store, err := history.Open(dbPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "rescore: open db:", err)
		return 1
	}
	defer store.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	opts := api.RescoreOptions{
		Mode:             *f.mode,
		Apply:            *f.apply,
		Limit:            *f.limit,
		ReportID:         strings.ToLower(strings.TrimSpace(*f.reportID)),
		SinceID:          *f.sinceID,
		UntilID:          *f.untilID,
		Chunk:            *f.chunk,
		LegacySingleTrap: *f.legacySingleTrap,
	}
	for _, st := range strings.Split(*f.statuses, ",") {
		if st = strings.TrimSpace(st); st != "" {
			opts.Statuses = append(opts.Statuses, st)
		}
	}
	var outFile *os.File
	var w *bufio.Writer
	if *f.out != "" {
		outFile, err = os.Create(*f.out)
		if err != nil {
			fmt.Fprintln(os.Stderr, "rescore: create out:", err)
			return 1
		}
		defer outFile.Close()
		w = bufio.NewWriterSize(outFile, 1<<20)
		defer w.Flush()
		opts.Out = w
	}
	stats, err := api.RunRescore(ctx, store, opts)
	if stats != nil {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		_ = enc.Encode(stats)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "rescore:", err)
		return 1
	}
	return 0
}
