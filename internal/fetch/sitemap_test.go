package fetch

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/findable-page/findable/internal/audit"
)

const sitemapPath = "/sitemap.xml"

const pageHTML = `<!doctype html><html lang="en"><head><title>Page</title></head><body><h1>Hi</h1></body></html>`

func sitemapSite(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc(sitemapPath, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<sitemap><loc>%[1]s/posts.xml</loc></sitemap><sitemap><loc>%[1]s/pages.xml</loc></sitemap></sitemapindex>`, srv.URL)
	})
	mux.HandleFunc("/posts.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<url><loc> %[1]s/a </loc></url><url><loc>%[1]s/b</loc></url></urlset>`, srv.URL)
	})
	mux.HandleFunc("/pages.xml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `<urlset><url><loc>%[1]s/c</loc></url><url><loc>%[1]s/a</loc></url></urlset>`, srv.URL)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, pageHTML) })
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestSitemapURLsFollowsIndexAndDropsDuplicates(t *testing.T) {
	srv := sitemapSite(t)
	got, err := SitemapURLs(srv.Client(), srv.URL+sitemapPath, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{srv.URL + "/a", srv.URL + "/b", srv.URL + "/c"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("SitemapURLs = %v, want %v", got, want)
	}
}

func TestSitemapURLsRespectsLimit(t *testing.T) {
	srv := sitemapSite(t)
	got, err := SitemapURLs(srv.Client(), srv.URL+sitemapPath, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("SitemapURLs limit 2 = %v", got)
	}
}

func TestSitemapURLsFailsOnMissingSitemap(t *testing.T) {
	srv := sitemapSite(t)
	srv.Config.Handler = http.NotFoundHandler()
	if _, err := SitemapURLs(srv.Client(), srv.URL+sitemapPath, 5); err == nil {
		t.Error("want an error for a 404 sitemap")
	}
}

func TestSitemapURLsFailsWhenAllChildrenFail(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != sitemapPath {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintf(w, `<sitemapindex><sitemap><loc>%s/missing.xml</loc></sitemap></sitemapindex>`, srv.URL)
	}))
	t.Cleanup(srv.Close)
	urls, err := SitemapURLs(srv.Client(), srv.URL+sitemapPath, 5)
	if err == nil || !strings.Contains(err.Error(), "/missing.xml") {
		t.Errorf("SitemapURLs = %v, %v; want child error", urls, err)
	}
}

func TestSitemapURLsKeepsWorkingChildren(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case sitemapPath:
			_, _ = fmt.Fprintf(w, `<sitemapindex><sitemap><loc>%[1]s/missing.xml</loc></sitemap><sitemap><loc>%[1]s/good.xml</loc></sitemap></sitemapindex>`, srv.URL)
		case "/good.xml":
			_, _ = fmt.Fprintf(w, `<urlset><url><loc>%s/page</loc></url></urlset>`, srv.URL)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	urls, err := SitemapURLs(srv.Client(), srv.URL+sitemapPath, 5)
	if err != nil || len(urls) != 1 || urls[0] != srv.URL+"/page" {
		t.Errorf("SitemapURLs = %v, %v; want working page", urls, err)
	}
}

func TestSitemapURLsAllowsEmptyWorkingChild(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case sitemapPath:
			_, _ = fmt.Fprintf(w, `<sitemapindex><sitemap><loc>%[1]s/missing.xml</loc></sitemap><sitemap><loc>%[1]s/empty.xml</loc></sitemap></sitemapindex>`, srv.URL)
		case "/empty.xml":
			_, _ = fmt.Fprint(w, `<urlset/>`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	urls, err := SitemapURLs(srv.Client(), srv.URL+sitemapPath, 5)
	if err != nil || len(urls) != 0 {
		t.Errorf("SitemapURLs = %v, %v; want empty successful result", urls, err)
	}
}

func TestScanAllAuditsEachURL(t *testing.T) {
	srv := sitemapSite(t)
	var seen []string
	pages, err := ScanAll(srv.Client(), []string{srv.URL + "/a", srv.URL + "/b"}, CrawlOptions{
		OnPage: func(done, total int, p audit.Page) { seen = append(seen, fmt.Sprintf("%d/%d %s", done, total, p.URL)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[1].URL != srv.URL+"/b" || pages[0].Scan.SEO.Score == nil {
		t.Errorf("ScanAll pages = %+v", pages)
	}
	if len(seen) != 2 || seen[1] != "2/2 "+srv.URL+"/b" {
		t.Errorf("progress = %v", seen)
	}
}

func TestSitemapURLsFetchesEachSitemapOnce(t *testing.T) {
	hits := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = fmt.Fprintf(w, `<sitemapindex><sitemap><loc>%[1]s/sitemap.xml</loc></sitemap><sitemap><loc>%[1]s/sitemap.xml</loc></sitemap></sitemapindex>`, srv.URL)
	}))
	t.Cleanup(srv.Close)
	if _, err := SitemapURLs(srv.Client(), srv.URL+sitemapPath, 5); err != nil {
		t.Fatal(err)
	}
	if hits != 1 {
		t.Errorf("self-referencing sitemap fetched %d times, want 1", hits)
	}
}

func TestScanAllNamesTheCountWhenEveryPageFails(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	_, err := ScanAll(srv.Client(), []string{srv.URL + "/a", srv.URL + "/b"}, CrawlOptions{})
	if err == nil || !strings.Contains(err.Error(), "all 2 pages failed") {
		t.Errorf("ScanAll error = %v", err)
	}
}
