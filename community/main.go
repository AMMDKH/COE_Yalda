package main

import (
	"context"
	"embed"
	"flag"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"nabard-community/internal/api"
	"nabard-community/internal/crawler"
	"nabard-community/internal/db"
)

var pool *pgxpool.Pool

// adminFiles embeds the static admin dashboard (index.html, app.js,
// style.css) into the binary so the whole admin UI ships with the server.
//
//go:embed admin
var adminFiles embed.FS

// crawlInterval is how often the background crawler runs. A full pass over
// both listings takes several minutes (47 list pages plus their detail pages,
// rate-limited to one request per 500ms), so an hourly tick never overlaps
// with the previous pass: the tick handler is synchronous.
const crawlInterval = 1 * time.Hour

func main() {
	crawlOnce := flag.Bool("crawl-once", false, "run a single crawl of the COE site, then exit")
	translateOnce := flag.Bool("translate-once", false, "translate the empty *_fa fields of existing rows once, then exit")
	translateLimit := flag.Int("translate-limit", 0, "with -translate-once: cap the number of rows processed (0 = all)")
	flag.Parse()

	if *crawlOnce {
		if err := runCrawlOnce(); err != nil {
			log.Fatalf("crawl-once: %v", err)
		}
		return
	}

	if *translateOnce {
		if err := runTranslateOnce(*translateLimit); err != nil {
			log.Fatalf("translate-once: %v", err)
		}
		return
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8086"
	}

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		log.Printf("warning: DATABASE_URL not set, running without postgres")
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		p, err := db.Connect(ctx)
		if err != nil {
			log.Printf("warning: postgres connection failed: %v", err)
		} else if err := db.Migrate(ctx, p); err != nil {
			log.Printf("warning: schema migration failed: %v", err)
		} else {
			pool = p
			log.Printf("connected to postgres, schema migrated")
		}
	}

	startCrawler(context.Background(), pool)

	log.Printf("listening on :%s", port)
	log.Fatal(http.ListenAndServe(":"+port, newMux(pool)))
}

// newMux builds the top-level routes: the liveness probe, the embedded admin
// dashboard under /admin/, and the public + admin API at every other path.
func newMux(pool *pgxpool.Pool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		// The dashboard references its assets with relative URLs, which
		// resolve correctly only when the path ends in a slash.
		http.Redirect(w, r, "/admin/", http.StatusMovedPermanently)
	})
	sub, err := fs.Sub(adminFiles, "admin")
	if err != nil {
		// Unreachable: go:embed fails the build if admin/ is missing.
		panic(err)
	}
	mux.Handle("/admin/", http.StripPrefix("/admin/", http.FileServer(http.FS(sub))))
	// Public API (CORS-enabled): announcements + health. Serves 503s on the
	// DB-backed routes when postgres is unavailable instead of panicking.
	mux.Handle("/", api.NewHandler(pool))
	return mux
}

// runCrawlOnce connects to Postgres (DATABASE_URL), migrates the schema,
// runs one crawl pass and logs the number of upserted items. Used by the
// -crawl-once flag.
func runCrawlOnce() error {
	ctx := context.Background()
	p, err := db.Connect(ctx)
	if err != nil {
		return err
	}
	defer p.Close()
	if err := db.Migrate(ctx, p); err != nil {
		return err
	}
	return crawlAndLog(ctx, p)
}

// runTranslateOnce connects to Postgres (DATABASE_URL), migrates the schema
// and runs the translation pass over the existing rows once, logging how
// many rows and fields were filled. Used by the -translate-once flag (with
// the optional -translate-limit cap); it backfills rows crawled before the
// pipeline translated them.
func runTranslateOnce(limit int) error {
	ctx := context.Background()
	p, err := db.Connect(ctx)
	if err != nil {
		return err
	}
	defer p.Close()
	if err := db.Migrate(ctx, p); err != nil {
		return err
	}
	rows, fields, err := crawler.TranslatePending(ctx, p, limit)
	if err != nil {
		return err
	}
	log.Printf("translate-once: filled %d fields in %d rows", fields, rows)
	return nil
}

// startCrawler launches the hourly crawl loop in its own goroutine. It is a
// no-op when the scheduler is disabled via CRAWL_ENABLED or when postgres is
// unavailable. Ticks are handled synchronously, so a long pass can never
// overlap the next tick (a tick arriving mid-pass is dropped).
func startCrawler(ctx context.Context, pool *pgxpool.Pool) {
	if !crawlEnabled() {
		log.Printf("crawler scheduler disabled (CRAWL_ENABLED=%q)", os.Getenv("CRAWL_ENABLED"))
		return
	}
	if pool == nil {
		log.Printf("crawler scheduler disabled: postgres unavailable")
		return
	}
	log.Printf("crawler scheduler started: crawling every %s", crawlInterval)
	go func() {
		ticker := time.NewTicker(crawlInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				log.Printf("crawler scheduler stopped")
				return
			case <-ticker.C:
				log.Printf("crawler: scheduled crawl starting")
				_ = crawlAndLog(ctx, pool)
			}
		}
	}()
}

// crawlEnabled reports whether the background crawler should run.
// CRAWL_ENABLED defaults to true; "0", "false", "no" and "off"
// (case-insensitive, surrounding whitespace ignored) disable it.
func crawlEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CRAWL_ENABLED"))) {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

// crawlAndLog runs one crawl pass and logs its outcome. The item count is
// always logged in the shared "crawl completed: N items" format — including
// on failure, where N is what the pass managed to upsert before erroring.
// The error is returned so callers can decide how loud to be; the scheduler
// only logs it and waits for the next tick.
func crawlAndLog(ctx context.Context, pool *pgxpool.Pool) error {
	n, err := crawler.Crawl(ctx, pool)
	log.Printf("crawl completed: %d items", n)
	if err != nil {
		log.Printf("crawler: crawl error: %v", err)
	}
	return err
}
