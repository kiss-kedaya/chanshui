package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/kiss-kedaya/chanshui/internal/api"
	"github.com/kiss-kedaya/chanshui/internal/history"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8770", "local listen address")
	db := flag.String("db", ".local/history.db", "local SQLite path")
	web := flag.String("web", "web/out-build", "Next.js static export directory")
	allowPrivate := flag.Bool("allow-private", false, "allow private gateway targets for local mock testing")
	skipRecover := flag.Bool("skip-recover", false, "do not mark another instance's queued/running jobs interrupted during a rolling start")
	workers := flag.Int("workers", 16, "maximum concurrently executing jobs")
	queue := flag.Int("queue", 128, "bounded waiting jobs")
	upstream := flag.Int("upstream-concurrency", 64, "global upstream request cap")
	rf := rescoreFlags{
		enabled:          flag.Bool("rescore", false, "re-evaluate historical reports against current anti-cheat/scoring and exit (dry run unless -rescore-apply)"),
		mode:             flag.String("rescore-mode", "full", "rescore mode: anticheat (only rows whose anti-cheat verdict changes) or full (current scoring for every row)"),
		apply:            flag.Bool("rescore-apply", false, "write rescored rows (default is a dry run)"),
		limit:            flag.Int("rescore-limit", 0, "maximum rows to scan (0 = all)"),
		reportID:         flag.String("rescore-report", "", "rescore only this report ID"),
		sinceID:          flag.Int64("rescore-since-id", 0, "only rows with id > this"),
		untilID:          flag.Int64("rescore-until-id", 0, "only rows with id <= this (0 = no bound)"),
		chunk:            flag.Int("rescore-chunk", 100, "rows per transaction"),
		out:              flag.String("rescore-out", "", "write per-row JSONL diff to this file"),
		statuses:         flag.String("rescore-statuses", "done,partial", "comma-separated detection statuses to rescore"),
		legacySingleTrap: flag.Bool("rescore-legacy-single-trap", true, "re-judge pre-v0.1.122 single-trap reports whose trap-1 fails with a tampered/spliced anchor"),
	}
	flag.Parse()
	if *rf.enabled {
		os.Exit(runRescoreCommand(*db, rf))
	}
	host, _, e := net.SplitHostPort(*addr)
	if e != nil || (host != "" && net.ParseIP(host) == nil) {
		log.Fatal("invalid listen address")
	}
	if _, e := os.Stat(filepath.Join(*web, "index.html")); e != nil {
		log.Fatal("missing web export: run scripts/start-local.ps1")
	}
	store, e := history.Open(*db)
	if e != nil {
		log.Fatal(e)
	}
	defer store.Close()
	apiServer, e := api.New(store, api.Options{AutoSync: true, AllowPrivate: *allowPrivate, SkipRecover: *skipRecover, Workers: *workers, QueueSize: *queue, MaxRequests: *upstream})
	if e != nil {
		log.Fatal(e)
	}
	defer apiServer.Close()
	app := apiServer.Handler()
	static := http.FileServer(http.Dir(*web))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("X-Robots-Tag", "noindex, nofollow")
			app.ServeHTTP(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		// Hashed assets never change, but a miss must not be cached: the
		// browser or an edge would keep a transient 404 after the file lands.
		cache := "no-store"
		cleaned := path.Clean(r.URL.Path)
		switch {
		case strings.HasPrefix(r.URL.Path, "/_next/static/"):
			if info, err := os.Stat(filepath.Join(*web, filepath.FromSlash(cleaned))); err == nil && info.Mode().IsRegular() {
				cache = "public, max-age=31536000, immutable"
			}
		case cleaned == "/robots.txt" || cleaned == "/sitemap.xml" || cleaned == "/llms.txt" || cleaned == "/manifest.webmanifest":
			if info, err := os.Stat(filepath.Join(*web, filepath.FromSlash(cleaned))); err == nil && info.Mode().IsRegular() {
				cache = "public, max-age=3600"
				if cleaned == "/manifest.webmanifest" {
					w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
				}
			}
		case cleaned == "/favicon.ico" || cleaned == "/og-image.png" || cleaned == "/apple-touch-icon.png" || cleaned == "/icon-192.png" || cleaned == "/icon-512.png" || cleaned == "/icon.svg":
			if info, err := os.Stat(filepath.Join(*web, filepath.FromSlash(cleaned))); err == nil && info.Mode().IsRegular() {
				cache = "public, max-age=86400"
			}
		case cleaned == "/admin" || cleaned == "/admin.html":
			w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		case cleaned == "/" || cleaned == "/index.html" || cleaned == "/docs" || cleaned == "/docs.html" || cleaned == "/history" || cleaned == "/history.html":
			cache = "public, no-cache, must-revalidate"
			canon := "https://chanshui.dev/"
			switch cleaned {
			case "/docs", "/docs.html":
				canon = "https://chanshui.dev/docs"
			case "/history", "/history.html":
				canon = "https://chanshui.dev/history"
			}
			w.Header().Set("Link", fmt.Sprintf("<%s>; rel=\"canonical\"", canon))
		}
		w.Header().Set("Cache-Control", cache)
		if r.URL.Path == "/history" || r.URL.Path == "/admin" || r.URL.Path == "/docs" {
			copy := r.Clone(r.Context())
			copy.URL.Path = r.URL.Path + ".html"
			static.ServeHTTP(w, copy)
			return
		}
		static.ServeHTTP(w, r)
	})
	srv := &http.Server{Addr: *addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	stopDrainSignal := installDrainSignal(apiServer, ctx)
	defer stopDrainSignal()
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	fmt.Printf("掺水？本地检测站 http://%s\n", *addr)
	if e := srv.ListenAndServe(); e != nil && e != http.ErrServerClosed {
		log.Fatal(e)
	}
}
