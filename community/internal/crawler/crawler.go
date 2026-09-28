// Package crawler pulls announcements from the global COE website
// (https://coe.leme.hk.cn/) and upserts them into Postgres via the db
// layer. It walks the noticelist and activitylist listings, fetches every
// detail page, and stores the English fields. When the translation pass is
// enabled (TRANSLATE_ENABLED, default on), each upserted item's *_fa fields
// are machine-translated through the Metis proxy as a follow-up UPDATE —
// only fields that are still empty, and never the status.
//
// List pages are Vue SSR pages: each entry is an <a
// href="/newsdetail-{id}.html"> holding two <span>s — title plus an <i>
// date "MM-DD" in the first, a one-sentence summary in the second. Detail
// pages carry the full date in a .author block and the article body in a
// .news-details block.
package crawler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/net/html"

	"nabard-community/internal/db"
)

const (
	baseURL         = "https://coe.leme.hk.cn"
	requestTimeout  = 10 * time.Second
	requestInterval = 500 * time.Millisecond
	maxBodyBytes    = 5 << 20 // list/detail pages are ~110 KB
)

// listSource describes one paginated listing on the COE site.
type listSource struct {
	category string // announcement category: "notice" | "activity"
	path     string // URL path, e.g. "noticelist"
	pages    int    // pages to crawl: index-0 .. index-(pages-1)
}

// listSources is the complete crawl scope. Page counts come from the live
// pagination analysis (noticelist 44 pages, activitylist 3 pages).
var listSources = []listSource{
	{category: "notice", path: "noticelist", pages: 44},
	{category: "activity", path: "activitylist", pages: 3},
}

// ListItem is one entry parsed from a list page.
type ListItem struct {
	SourceID string // "newsdetail-2301"
	Title    string
	Date     string // MM-DD as shown on the list page
	Summary  string // one-sentence summary paragraph
	URL      string // absolute detail page URL
}

// detailHrefRe matches the anchors that link list entries to their detail
// pages. A list page can reference a newsdetail id more than once (e.g.
// sidebar links); parseListPage keeps only the first occurrence.
var detailHrefRe = regexp.MustCompile(`^/newsdetail-(\d+)\.html$`)

// newHTTPClient returns the client used for every request: one shared
// timeout of 10s per request (global constraint).
func newHTTPClient() *http.Client {
	return &http.Client{Timeout: requestTimeout}
}

// Crawl walks every list page in listSources and, for each entry, fetches
// the detail page and upserts it. It returns the number of successfully
// upserted items. Requests are spaced 500ms apart and each has a 10s
// timeout. An empty or 404 list page ends that listing early. Transient
// failures on individual pages or items are logged and skipped; the crawl
// aborts only on context cancellation or a persistent list error.
//
// One reusable translation client is built for the whole pass (when the
// pass is enabled) and handed to every item, so translated upserts never
// pay a fresh TLS handshake per field.
func Crawl(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	client := newHTTPClient()
	tr := newTranslator()
	total := 0
	for _, src := range listSources {
		n, err := crawlList(ctx, client, pool, tr, src.category, src.path, src.pages)
		if err != nil {
			return total, fmt.Errorf("crawl %s: %w", src.path, err)
		}
		total += n
		log.Printf("crawler: %s complete: %d items upserted", src.path, n)
	}
	return total, nil
}

// listPageURL builds the URL for a page of a listing. Page 0 is the bare
// path (/noticelist); further pages use /noticelist/index-N.html.
func listPageURL(path string, page int) string {
	if page == 0 {
		return baseURL + "/" + path
	}
	return fmt.Sprintf("%s/%s/index-%d.html", baseURL, path, page)
}

// crawlList walks a single listing page by page. Each page's entries are
// fetched and upserted in order before moving on. The loop stops early when
// a page is missing (404) or yields no entries.
func crawlList(ctx context.Context, client *http.Client, pool *pgxpool.Pool, tr translator, category, path string, pages int) (int, error) {
	upserted := 0
	for page := 0; page < pages; page++ {
		listURL := listPageURL(path, page)
		if err := sleepBetween(ctx); err != nil {
			return upserted, err
		}
		body, status, err := fetchPage(ctx, client, listURL)
		if err != nil {
			log.Printf("crawler: fetch %s: %v", listURL, err)
			continue
		}
		if status == http.StatusNotFound {
			log.Printf("crawler: %s: 404, no more pages in %s", listURL, path)
			break
		}
		if status != http.StatusOK {
			log.Printf("crawler: %s: status %d, skipping page", listURL, status)
			continue
		}
		items, err := parseListPage(body)
		if err != nil {
			log.Printf("crawler: parse %s: %v", listURL, err)
			continue
		}
		if len(items) == 0 {
			log.Printf("crawler: %s: empty page, no more pages in %s", listURL, path)
			break
		}

		for _, item := range items {
			if err := sleepBetween(ctx); err != nil {
				return upserted, err
			}
			if err := crawlItem(ctx, client, pool, tr, category, item); err != nil {
				log.Printf("crawler: %s: %v", item.SourceID, err)
				continue
			}
			upserted++
		}
	}
	return upserted, nil
}

// crawlItem fetches one detail page, parses it and upserts the result. The
// Persian fields and the status are left empty by the upsert — the db layer
// fills defaults on insert and preserves existing values on conflict. When a
// translator is provided, the still-empty *_fa fields are then translated as
// a follow-up UPDATE (never touching the status); translation failures are
// logged and do not fail the item, which was already upserted.
func crawlItem(ctx context.Context, client *http.Client, pool *pgxpool.Pool, tr translator, category string, item ListItem) error {
	body, status, err := fetchPage(ctx, client, item.URL)
	if err != nil {
		return fmt.Errorf("fetch detail: %w", err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("detail status %d", status)
	}

	title, publishedAt, content, err := parseDetailPage(body)
	if err != nil {
		return fmt.Errorf("parse detail: %w", err)
	}
	// Never upsert a body-less parse: on conflict the upsert would wipe a
	// previously stored content_en with an empty string.
	if content == "" {
		return errors.New("detail body empty, skipping")
	}
	if title == "" {
		title = item.Title
	}
	if publishedAt == "" {
		publishedAt = item.Date
	}

	a := &db.Announcement{
		SourceID:    item.SourceID,
		Category:    category,
		TitleEn:     title,
		SummaryEn:   item.Summary,
		ContentEn:   content,
		SourceURL:   item.URL,
		PublishedAt: normalizePublishedAt(publishedAt),
	}
	if err := db.UpsertAnnouncement(ctx, pool, a); err != nil {
		return fmt.Errorf("upsert: %w", err)
	}
	if tr != nil {
		if err := translateItem(ctx, pool, tr, a.ID); err != nil {
			log.Printf("crawler: %s: translate: %v", item.SourceID, err)
		}
	}
	return nil
}

// fetchPage performs one GET with the shared client timeout and a body size
// cap. The returned status is the HTTP status code.
func fetchPage(ctx context.Context, client *http.Client, url string) (string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("User-Agent", "nabard-community-crawler/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return "", resp.StatusCode, err
	}
	return string(body), resp.StatusCode, nil
}

// sleepBetween waits requestInterval (500ms) between requests, aborting
// early when the context is cancelled.
func sleepBetween(ctx context.Context) error {
	t := time.NewTimer(requestInterval)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// normalizePublishedAt rewrites the detail page's "2026/09/20 02:00:00"
// into "2026-09-20 02:00:00" so the TEXT column sorts lexicographically
// (published_at DESC). List-style "MM-DD" values pass through unchanged.
func normalizePublishedAt(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), "/", "-")
}

// --- HTML parsing helpers -------------------------------------------------

// parseListPage extracts the entries from a list page: every <a
// href="/newsdetail-{id}.html"> anchor, with the title (minus the trailing
// date), the MM-DD date and the summary paragraph. Duplicate source ids on
// the page are kept only once, in first-seen order.
func parseListPage(page string) ([]ListItem, error) {
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		return nil, fmt.Errorf("parse html: %w", err)
	}

	var items []ListItem
	seen := map[string]bool{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			if m := detailHrefRe.FindStringSubmatch(attrVal(n, "href")); m != nil {
				id := m[1]
				sourceID := "newsdetail-" + id
				if !seen[sourceID] {
					seen[sourceID] = true
					items = append(items, ListItem{
						SourceID: sourceID,
						Title:    listTitle(n),
						Date:     listDate(n),
						Summary:  listSummary(n),
						URL:      baseURL + "/newsdetail-" + id + ".html",
					})
				}
				return // detail links never nest inside each other
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return items, nil
}

// listDate returns the text of the first <i>/<em> element inside the entry
// anchor — the MM-DD date.
func listDate(anchor *html.Node) string {
	d := findFirst(anchor, func(n *html.Node) bool {
		return n.Type == html.ElementNode && (n.Data == "i" || n.Data == "em")
	})
	if d == nil {
		return ""
	}
	return collapseWS(textContent(d))
}

// listTitle returns the text of the first <span> with the trailing date
// removed ("The newest Kingdom 586 arrives!" without the "09-20").
func listTitle(anchor *html.Node) string {
	s := findFirst(anchor, isElem("span"))
	if s == nil {
		return ""
	}
	title := collapseWS(textContent(s))
	if d := listDate(anchor); d != "" {
		title = strings.TrimSpace(strings.TrimSuffix(title, d))
	}
	return title
}

// listSummary returns the text of the second <span> in the entry, the
// one-sentence summary. Entries without one yield an empty string.
func listSummary(anchor *html.Node) string {
	spans := findAll(anchor, isElem("span"))
	if len(spans) < 2 {
		return ""
	}
	return collapseWS(textContent(spans[1]))
}

// parseDetailPage extracts (title, publishedAt, content) from a detail
// page: the <h1> title, the second <span> of the .author block
// ("2026/09/20 02:00:00") and the text of the .news-details block with
// tags stripped and paragraphs kept on separate lines.
func parseDetailPage(page string) (title, publishedAt, content string, err error) {
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		return "", "", "", fmt.Errorf("parse html: %w", err)
	}

	if h1 := findFirst(doc, isElem("h1")); h1 != nil {
		title = collapseWS(textContent(h1))
	}

	author := findFirst(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "div" && hasClass(n, "author")
	})
	if author != nil {
		spans := findAll(author, isElem("span"))
		if len(spans) >= 2 {
			publishedAt = collapseWS(textContent(spans[1]))
		}
	}

	details := findFirst(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "div" && hasClass(n, "news-details")
	})
	if details != nil {
		content = blockText(details)
	}
	return title, publishedAt, content, nil
}

// blockTags are the elements that separate content lines in blockText.
var blockTags = map[string]bool{
	"p": true, "br": true, "div": true, "li": true, "ul": true, "ol": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"tr": true, "table": true, "img": true, "blockquote": true,
}

// blockText flattens a subtree to plain text: every block-level element
// starts and ends a line, <br> is a line break, &nbsp; becomes a space, and
// blank lines are dropped.
func blockText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		switch {
		case x.Type == html.TextNode:
			b.WriteString(x.Data)
		case x.Type == html.ElementNode && x.Data == "br":
			b.WriteString("\n")
		case x.Type == html.ElementNode && blockTags[x.Data]:
			b.WriteString("\n")
			for c := x.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
			b.WriteString("\n")
		default:
			for c := x.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
	}
	walk(n)

	s := strings.ReplaceAll(b.String(), " ", " ")
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		if ln = strings.TrimSpace(ln); ln != "" {
			out = append(out, ln)
		}
	}
	return strings.Join(out, "\n")
}

// --- generic tree helpers -------------------------------------------------

// isElem matches an element node with the given tag name.
func isElem(tag string) func(*html.Node) bool {
	return func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == tag
	}
}

// attrVal returns the value of an attribute, or "" when absent.
func attrVal(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// hasClass reports whether the node's class attribute contains the given
// class.
func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attrVal(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

// findFirst returns the first node in the subtree (depth-first) that
// satisfies pred, or nil.
func findFirst(n *html.Node, pred func(*html.Node) bool) *html.Node {
	if pred(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findFirst(c, pred); found != nil {
			return found
		}
	}
	return nil
}

// findAll returns every node in the subtree (depth-first, document order)
// that satisfies pred.
func findAll(n *html.Node, pred func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	if pred(n) {
		out = append(out, n)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, findAll(c, pred)...)
	}
	return out
}

// textContent concatenates all text in the subtree (entities are already
// decoded by the parser).
func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// collapseWS squeezes runs of whitespace into single spaces and trims.
func collapseWS(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
