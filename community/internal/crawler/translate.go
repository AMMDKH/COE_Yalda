package crawler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"nabard-community/internal/db"
	"nabard-community/internal/translate"
)

// translator is the subset of translate.Client the pipeline depends on. The
// interface keeps the pass testable with a fake translator.
type translator interface {
	TranslateENtoFA(ctx context.Context, text string) (string, error)
}

// translateEnabled reports whether the translation pass should run.
// TRANSLATE_ENABLED defaults to true; "0", "false", "no" and "off"
// (case-insensitive, surrounding whitespace ignored) disable it.
func translateEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TRANSLATE_ENABLED"))) {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

// newTranslator builds the single reusable translation client for a pipeline
// run (one per pass, per the Task 6 review ruling — never one per call). It
// returns nil when the pass is disabled or the client cannot be built: the
// crawl is the primary function and must not fail because translation is
// unavailable.
func newTranslator() translator {
	if !translateEnabled() {
		log.Printf("crawler: translation pass disabled (TRANSLATE_ENABLED=%q)", os.Getenv("TRANSLATE_ENABLED"))
		return nil
	}
	tr, err := translate.NewFromEnv()
	if err != nil {
		log.Printf("crawler: translation pass disabled: %v", err)
		return nil
	}
	return tr
}

// translateItem translates the still-empty *_fa fields of the row just
// upserted (id) and writes them back as a follow-up UPDATE. The row's fa
// state is re-read after the upsert: on a conflict the upsert preserves
// existing translations, so only fields that are actually empty are
// translated. Errors are returned to the caller (crawlItem logs and
// continues) — the item itself was already upserted successfully.
func translateItem(ctx context.Context, pool *pgxpool.Pool, tr translator, id int64) error {
	cur, err := db.GetAnnouncement(ctx, pool, id)
	if err != nil {
		return fmt.Errorf("read fa state: %w", err)
	}
	written, err := fillTranslation(ctx, pool, tr, cur)
	if err != nil {
		return err
	}
	if written > 0 {
		log.Printf("crawler: %s: translated %d field(s)", cur.SourceID, written)
	}
	return nil
}

// TranslatePending runs the translation pass over existing DB rows: every
// announcement that still has an empty *_fa field with a non-empty *_en
// source is translated one at a time, all through one reusable client built
// from the environment. It returns the number of rows and fields filled.
// limit <= 0 means every pending row. A disabled pass (TRANSLATE_ENABLED) is
// an error here, because the caller (-translate-once) asked for translation
// explicitly.
func TranslatePending(ctx context.Context, pool *pgxpool.Pool, limit int) (int, int, error) {
	if !translateEnabled() {
		return 0, 0, errors.New("translation pass disabled (TRANSLATE_ENABLED)")
	}
	tr, err := translate.NewFromEnv()
	if err != nil {
		return 0, 0, err
	}
	return translatePendingRows(ctx, pool, tr, limit)
}

// translatePendingRows is the body of the translation pass, separated from
// client construction so tests can inject a fake translator. Row-level
// failures are logged and skipped, mirroring the crawler; rows whose fields
// were all filled already count nothing. The returned error is non-nil only
// when every attempted row failed — a systematic failure (e.g. a bad API
// key) must not look like a successful pass to the caller.
func translatePendingRows(ctx context.Context, pool *pgxpool.Pool, tr translator, limit int) (int, int, error) {
	rows, err := db.ListUntranslated(ctx, pool, limit)
	if err != nil {
		return 0, 0, fmt.Errorf("list untranslated: %w", err)
	}

	filledRows, filledFields, failedRows := 0, 0, 0
	for _, a := range rows {
		if err := ctx.Err(); err != nil {
			return filledRows, filledFields, err
		}
		n, err := fillTranslation(ctx, pool, tr, a)
		if err != nil && n == 0 {
			failedRows++
			log.Printf("crawler: %s: translate: %v", a.SourceID, err)
			continue
		}
		if n > 0 {
			filledRows++
			filledFields += n
			if err != nil {
				log.Printf("crawler: %s: partially translated %d field(s): %v", a.SourceID, n, err)
			} else {
				log.Printf("crawler: %s: translated %d field(s)", a.SourceID, n)
			}
		}
	}
	if failedRows > 0 && filledRows == 0 {
		return 0, 0, fmt.Errorf("all %d pending rows failed to translate", failedRows)
	}
	return filledRows, filledFields, nil
}

// fillTranslation translates each *_fa field of a that is empty while the
// corresponding *_en field is not, then writes the results back with
// db.SetFaFields (guarded per-column updates that never touch status). It
// returns the number of fields written. Field failures do not abort the row:
// the fields that did translate are still written, and the first error is
// returned for logging.
func fillTranslation(ctx context.Context, pool *pgxpool.Pool, tr translator, a db.Announcement) (int, error) {
	var firstErr error
	titleFa, err := translateField(ctx, tr, "title", a.TitleEn, a.TitleFa)
	if err != nil && firstErr == nil {
		firstErr = err
	}
	summaryFa, err := translateField(ctx, tr, "summary", a.SummaryEn, a.SummaryFa)
	if err != nil && firstErr == nil {
		firstErr = err
	}
	contentFa, err := translateField(ctx, tr, "content", a.ContentEn, a.ContentFa)
	if err != nil && firstErr == nil {
		firstErr = err
	}

	written, err := db.SetFaFields(ctx, pool, a.ID, titleFa, summaryFa, contentFa)
	if err != nil {
		return written, err
	}
	return written, firstErr
}

// translateField returns the Persian translation of en when fa is empty and
// en is not, and "" (nothing to write) otherwise. A translation of an
// already-filled field is never attempted — that would waste API calls.
func translateField(ctx context.Context, tr translator, label, en, fa string) (string, error) {
	if fa != "" || strings.TrimSpace(en) == "" {
		return "", nil
	}
	out, err := tr.TranslateENtoFA(ctx, en)
	if err != nil {
		return "", fmt.Errorf("%s: %w", label, err)
	}
	return out, nil
}
