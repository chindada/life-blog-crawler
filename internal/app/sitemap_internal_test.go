package app

import (
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

const validSitemapXML = `<urlset><url><loc>https://example.com/one</loc></url><url><loc>https://example.com/two</loc></url></urlset>`
const sitemapDoctypeFixture = "<!DOCTYPE urlset>"

// TestNewCrawlerLoadsSitemapSeeds checks that a valid sitemap adds its URLs after the home seed.
func TestNewCrawlerLoadsSitemapSeeds(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		const prolog = "\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
			`<?xml-stylesheet type="text/xsl" href="/sitemap.xsl"?>` + "\n<!-- valid leading comment -->\n"
		const epilog = "\n\t<!-- valid trailing comment --> <?sitemap done?>\r\n"
		_, _ = io.WriteString(w, prolog+validSitemapXML+epilog)
	}))
	t.Cleanup(srv.Close)

	crawler, err := NewCrawler([]string{srv.URL + "/x.xml"}, false, urlHome)
	if err != nil {
		t.Fatalf("NewCrawler: %v", err)
	}
	wantURLs := []string{"https://example.com/one", "https://example.com/two"}
	if len(crawler.urlInSite) != 2 ||
		!slices.Equal(crawler.urlInSite[0].urlArr, []string{urlHome}) ||
		!slices.Equal(crawler.urlInSite[1].urlArr, wantURLs) {
		t.Fatalf("unexpected sitemap seeds: %+v", crawler.urlInSite)
	}
}

// TestNewCrawlerLoadsInternalDoctype checks that a sitemap can declare its own elements and load its URL.
func TestNewCrawlerLoadsInternalDoctype(t *testing.T) {
	t.Parallel()

	const body = `<?xml version="1.0"?>
<!DOCTYPE urlset [
  <!ELEMENT urlset (url)>
  <!ATTLIST urlset xmlns CDATA #FIXED "http://www.sitemaps.org/schemas/sitemap/0.9">
  <!ELEMENT url (loc)>
  <!ELEMENT loc (#PCDATA)>
]>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <url><loc>https://example.com/with-doctype</loc></url>
</urlset>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)

	crawler, err := NewCrawler([]string{server.URL + "/sitemap.xml"}, false, urlHome)
	if err != nil {
		t.Fatalf("NewCrawler with internal DOCTYPE: %v", err)
	}
	wantURLs := []string{"https://example.com/with-doctype"}
	if len(crawler.urlInSite) != 2 || !slices.Equal(crawler.urlInSite[1].urlArr, wantURLs) {
		t.Fatalf("unexpected sitemap seeds: %+v", crawler.urlInSite)
	}
}

// TestNewCrawlerSitemapResponses checks that the constructor rejects bad responses, such as a 503 with valid XML.
func TestNewCrawlerSitemapResponses(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		status      int
		body        string
		redirect    bool
		closeServer bool
		wantDetail  string
		wantCause   any
	}{
		{name: "not-found-html", status: http.StatusNotFound, body: "<html></html>", wantDetail: "unexpected HTTP status 404"},
		{name: "non-ok-xml", status: http.StatusServiceUnavailable, body: validSitemapXML, wantDetail: "unexpected HTTP status 503"},
		{name: "ok-html", status: http.StatusOK, body: "<html></html>", wantDetail: "decode sitemap", wantCause: new(xml.UnmarshalError)},
		{name: "ok-malformed", status: http.StatusOK, body: "<urlset><url>", wantDetail: "decode sitemap", wantCause: new(*xml.SyntaxError)},
		{
			name: "leading-text", status: http.StatusOK, body: "upstream warning\n" + validSitemapXML,
			wantDetail: "decode sitemap", wantCause: new(*xml.SyntaxError),
		},
		{
			name: "malformed-tail-pi", status: http.StatusOK, body: validSitemapXML + "<?sitemap/done?>",
			wantDetail: "decode sitemap", wantCause: new(*xml.SyntaxError),
		},
		{
			name: "malformed-declaration", status: http.StatusOK, body: `<?xml standalone="yes"?>` + validSitemapXML,
			wantDetail: "decode sitemap", wantCause: new(*xml.SyntaxError),
		},
		{
			name: "duplicate-doctype", status: http.StatusOK, body: sitemapDoctypeFixture + sitemapDoctypeFixture + validSitemapXML,
			wantDetail: "decode sitemap", wantCause: new(*xml.SyntaxError),
		},
		{
			name: "epilog-doctype", status: http.StatusOK, body: validSitemapXML + sitemapDoctypeFixture,
			wantDetail: "decode sitemap", wantCause: new(*xml.SyntaxError),
		},
		{
			name: "arbitrary-directive", status: http.StatusOK, body: "<!DOCTYPEother urlset>" + validSitemapXML,
			wantDetail: "decode sitemap", wantCause: new(*xml.SyntaxError),
		},
		{
			name: "malformed-doctype", status: http.StatusOK, body: "<!DOCTYPE urlset bogus>" + validSitemapXML,
			wantDetail: "decode sitemap", wantCause: new(*xml.SyntaxError),
		},
		{name: "malformed-tail", status: http.StatusOK, body: validSitemapXML + "<", wantDetail: "decode sitemap", wantCause: new(*xml.SyntaxError)},
		{name: "second-root", status: http.StatusOK, body: validSitemapXML + "<urlset/>", wantDetail: "decode sitemap", wantCause: new(*xml.SyntaxError)},
		{name: "tail-text", status: http.StatusOK, body: validSitemapXML + "text", wantDetail: "decode sitemap", wantCause: new(*xml.SyntaxError)},
		{name: "tail-cdata", status: http.StatusOK, body: validSitemapXML + "<![CDATA[ ]]>", wantDetail: "decode sitemap", wantCause: new(*xml.SyntaxError)},
		{name: "ok-sitemapindex", status: http.StatusOK, body: "<sitemapindex></sitemapindex>", wantDetail: "decode sitemap", wantCause: new(xml.UnmarshalError)},
		{name: "redirect-to-404", status: http.StatusNotFound, body: "<html></html>", redirect: true, wantDetail: "unexpected HTTP status 404"},
		{name: "transport", closeServer: true, wantDetail: "get sitemap", wantCause: new(*url.Error)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.redirect && r.URL.Path == "/x.xml" {
					http.Redirect(w, r, "/missing.xml", http.StatusMovedPermanently)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			if tc.closeServer {
				srv.Close()
			}

			requestedURL := srv.URL + "/x.xml"
			crawler, err := NewCrawler([]string{requestedURL}, false, urlHome)

			if crawler != nil || err == nil || !strings.Contains(err.Error(), requestedURL) ||
				!strings.Contains(err.Error(), tc.wantDetail) {
				t.Fatalf("NewCrawler must fail with %q and %q, got %v", requestedURL, tc.wantDetail, err)
			}
			if tc.wantCause != nil && !errors.As(err, tc.wantCause) {
				t.Fatalf("error %T does not wrap %T: %v", err, tc.wantCause, err)
			}
		})
	}
}

// TestNewCrawlerStopsAtFirstFailedSitemap checks request ordering, including failure after one successful sitemap.
func TestNewCrawlerStopsAtFirstFailedSitemap(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		missingFirst bool
		wantRequests int32
	}{
		{name: "first-fails", missingFirst: true, wantRequests: 0},
		{name: "later-fails", wantRequests: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var validRequests atomic.Int32
			valid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				validRequests.Add(1)
				_, _ = io.WriteString(w, validSitemapXML)
			}))
			t.Cleanup(valid.Close)
			missing := httptest.NewServer(http.NotFoundHandler())
			t.Cleanup(missing.Close)

			urls := []string{valid.URL, missing.URL}
			if tc.missingFirst {
				slices.Reverse(urls)
			}
			crawler, err := NewCrawler(urls, false, urlHome)
			if got := validRequests.Load(); got != tc.wantRequests {
				t.Errorf("valid sitemap requests: got %d, want %d", got, tc.wantRequests)
			}
			if crawler != nil || err == nil || !strings.Contains(err.Error(), missing.URL) ||
				!strings.Contains(err.Error(), "unexpected HTTP status 404") {
				t.Fatalf("NewCrawler must fail with the status of %s, got %v", missing.URL, err)
			}
		})
	}
}
