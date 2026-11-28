// Package app package app
package app

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"lbc/internal/entity"

	"github.com/go-resty/resty/v2"
	"github.com/spf13/viper"
	"golang.org/x/net/html"
)

type Crawler struct {
	isMobile   bool
	siteMapURL []string
	urlInSite  []urlInSite
	additional []string

	urlMap     map[string]struct{}
	urlMapLock sync.RWMutex

	client *resty.Client
}

type urlInSite struct {
	urlArr []string
}

// NewCrawler configures the client and loads the sitemap seeds before returning.
// For example, the home URL can be passed as an additional seed.
func NewCrawler(siteMapURL []string, isMobile bool, additional ...string) (*Crawler, error) {
	c := &Crawler{
		siteMapURL: siteMapURL,
		isMobile:   isMobile,
		client:     resty.New(),
		urlMap:     make(map[string]struct{}),
		additional: additional,
	}

	if isMobile {
		c.client.SetHeader(
			"User-Agent",
			"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0_3 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1",
		)
	}
	if err := c.getSite(); err != nil {
		return nil, err
	}

	return c, nil
}

// getSite loads the extra seeds and validates each sitemap response, such as a 200 with an XML urlset root.
func (c *Crawler) getSite() error {
	c.urlInSite = append(c.urlInSite, urlInSite{urlArr: c.additional})
	for _, sitemapURL := range c.siteMapURL {
		resp, err := c.client.R().Get(sitemapURL)
		if err != nil {
			return fmt.Errorf("get sitemap %s: %w", sitemapURL, err)
		}
		if resp.StatusCode() != http.StatusOK {
			return fmt.Errorf("get sitemap %s: unexpected HTTP status %d", sitemapURL, resp.StatusCode())
		}

		var urlset entity.SiteMap
		if decodeErr := decodeSitemap(resp.Body(), &urlset); decodeErr != nil {
			return fmt.Errorf("decode sitemap %s: %w", sitemapURL, decodeErr)
		}

		var data urlInSite
		for _, url := range urlset.URL {
			data.urlArr = append(data.urlArr, url.Loc)
		}
		c.urlInSite = append(c.urlInSite, data)
		fmt.Fprintf(os.Stdout, "Found %d urls in %s\n", len(data.urlArr), sitemapURL)
	}
	return nil
}

// decodeSitemap validates the document boundaries and decodes a single urlset, which may follow an XML prolog.
func decodeSitemap(body []byte, urlset *entity.SiteMap) error {
	body = bytes.TrimPrefix(body, []byte("\uFEFF"))
	decoder := xml.NewDecoder(bytes.NewReader(body))

	var rootSeen, doctypeSeen bool
	for {
		start := decoder.InputOffset()
		line, _ := decoder.InputPos()
		token, err := decoder.Token()
		if err != nil {
			if rootSeen && errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}

		if root, ok := token.(xml.StartElement); ok && !rootSeen {
			if decodeErr := decoder.DecodeElement(urlset, &root); decodeErr != nil {
				return decodeErr
			}
			rootSeen = true
			continue
		}
		raw := body[start:decoder.InputOffset()]
		if _, ok := token.(xml.Directive); ok && !rootSeen && !doctypeSeen && validSitemapDoctype(raw) {
			doctypeSeen = true
			continue
		}
		if !validSitemapBoundary(token, raw, start == 0) {
			return &xml.SyntaxError{Msg: "unexpected or malformed content outside root element", Line: line}
		}
	}
}

const xmlWhitespace = " \t\r\n"

var sitemapXMLDeclaration = regexp.MustCompile(
	`^<\?xml[ \t\r\n]+version[ \t\r\n]*=[ \t\r\n]*(?:"1\.0"|'1\.0')` +
		`(?:[ \t\r\n]+encoding[ \t\r\n]*=[ \t\r\n]*(?:"[A-Za-z][A-Za-z0-9._-]*"|'[A-Za-z][A-Za-z0-9._-]*'))?` +
		`(?:[ \t\r\n]+standalone[ \t\r\n]*=[ \t\r\n]*(?:"(?:yes|no)"|'(?:yes|no)'))?[ \t\r\n]*\?>$`,
)

const xmlExternalIDLiteral = `(?:"[^"]*"|'[^']*')`

var sitemapDoctype = regexp.MustCompile(
	`(?s)^<!DOCTYPE[ \t\r\n]+([^ \t\r\n\[\]<>=/"']+)` +
		`(?:[ \t\r\n]+(?:SYSTEM[ \t\r\n]+` + xmlExternalIDLiteral +
		`|PUBLIC[ \t\r\n]+` + xmlExternalIDLiteral + `[ \t\r\n]+` + xmlExternalIDLiteral + `))?` +
		`[ \t\r\n]*(?:\[.*\][ \t\r\n]*)?>$`,
)

// validSitemapDoctype recognizes a declaration such as <!DOCTYPE urlset [...]>. The subset and external IDs stay opaque.
func validSitemapDoctype(raw []byte) bool {
	parts := sitemapDoctype.FindSubmatch(raw)
	if parts == nil {
		return false
	}

	name := string(parts[1])
	decoder := xml.NewDecoder(strings.NewReader("<" + name + "/>"))
	_, err := decoder.RawToken()
	return err == nil
}

// validSitemapBoundary accepts XML whitespace and comments, legal PIs such as <?sitemap done?>, and an initial declaration.
func validSitemapBoundary(token xml.Token, raw []byte, atStart bool) bool {
	switch value := token.(type) {
	case xml.CharData:
		// Raw bytes distinguish literal whitespace from whitespace in CDATA or character references.
		return len(bytes.Trim(raw, xmlWhitespace)) == 0
	case xml.Comment:
		return true
	case xml.ProcInst:
		if strings.EqualFold(value.Target, "xml") {
			return atStart && sitemapXMLDeclaration.Match(raw)
		}
		suffix := raw[len("<?")+len(value.Target):]
		return bytes.HasPrefix(suffix, []byte("?>")) ||
			(len(suffix) > 0 && strings.ContainsRune(xmlWhitespace, rune(suffix[0])))
	}
	return false
}

// getHTMLBody visits each target once and reports progress. For example, a 404 yields no body.
func (c *Crawler) getHTMLBody(target string) ([]byte, error) {
	c.urlMapLock.RLock()
	_, ok := c.urlMap[target]
	c.urlMapLock.RUnlock()
	if ok {
		return nil, nil
	}

	c.urlMapLock.Lock()
	c.urlMap[target] = struct{}{}
	c.urlMapLock.Unlock()

	if c.isMobile {
		if strings.Contains(target, "?noamp=mobile") {
			target = strings.ReplaceAll(target, "?noamp=mobile", "?amp=1")
		}
	} else {
		if strings.Contains(target, "?amp=1") {
			target = strings.ReplaceAll(target, "?amp=1", "?noamp=mobile")
		}
	}

	// if un, err := url.PathUnescape(target); err == nil {
	// 	fmt.Println(un)
	// }
	fmt.Fprint(os.Stdout, ".")
	resp, err := c.client.R().Get(target)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode() == http.StatusNotFound {
		return nil, nil
	}

	if resp.StatusCode() != http.StatusOK {
		return nil, errors.New("status code not ok")
	}

	return resp.Body(), nil
}

const (
	topDomain     = "tocandraw.com"
	urlTypePhp    = ".php"
	urlTypeWpJSON = "wp-json"
)

// foundURL collects eligible absolute URLs from an HTML subtree, including URLs in space-separated attributes.
func (c *Crawler) foundURL(n *html.Node, urlMap map[string]struct{}) {
	for _, attr := range n.Attr {
		for split := range strings.SplitSeq(attr.Val, " ") {
			parseURL, err := url.Parse(split)
			if err != nil {
				continue
			} else if !parseURL.IsAbs() {
				continue
			}
			switch {
			case !strings.Contains(parseURL.String(), topDomain):
				continue
			case strings.Contains(parseURL.String(), urlTypePhp), strings.Contains(parseURL.String(), urlTypeWpJSON):
				continue
			default:
				if _, ok := urlMap[parseURL.String()]; !ok {
					urlMap[parseURL.String()] = struct{}{}
				}
			}
		}
	}
	for node := n.FirstChild; node != nil; node = node.NextSibling {
		if node.Type == html.ElementNode {
			c.foundURL(node, urlMap)
		}
	}
}

func (c *Crawler) crawl(url string, waitGroup *sync.WaitGroup) {
	if waitGroup != nil {
		defer waitGroup.Done()
	}

	bo, err := c.getHTMLBody(url)
	if err != nil {
		return
	}

	if bo == nil {
		return
	}

	reader := bytes.NewReader(bo)
	doc, err := html.Parse(reader)
	if err != nil {
		return
	}

	subWaitGroup := &sync.WaitGroup{}
	urlMap := make(map[string]struct{})
	c.foundURL(doc, urlMap)
	for k := range urlMap {
		subWaitGroup.Add(1)
		go c.crawl(k, subWaitGroup)
	}
	subWaitGroup.Wait()
}

const maxConcurrentCrawls = 30

// Run visits seed URLs in batches. For example, a mobile run appends ?amp=1 to the seeds.
func (c *Crawler) Run() {
	waitGroup := &sync.WaitGroup{}
	for _, v := range c.urlInSite {
		var concurrency int
		for _, url := range v.urlArr {
			if concurrency > maxConcurrentCrawls {
				waitGroup.Wait()
				concurrency = 0
			}
			concurrency++
			waitGroup.Add(1)
			if c.isMobile {
				url = fmt.Sprintf("%s?amp=1", url)
			}
			go c.crawl(url, waitGroup)
		}
		waitGroup.Wait()
	}
}

const purgeWait = 45 * time.Second

// PurgeCache requests a full Cloudflare purge and waits after success, such as after an HTTP 200 response.
func (c *Crawler) PurgeCache() error {
	cloudflareAuth := viper.GetString("cloudflare-auth")
	cloudflareZoneID := viper.GetString("cloudflare-zone")

	resp, err := c.client.R().
		SetHeader("Authorization", cloudflareAuth).
		SetBody(map[string]any{
			"purge_everything": true,
		}).
		Post(fmt.Sprintf("https://api.cloudflare.com/client/v4/zones/%s/purge_cache", cloudflareZoneID))
	if err != nil {
		return err
	}

	if resp.StatusCode() != http.StatusOK {
		fmt.Fprintln(os.Stdout, resp.String())
		return errors.New("status code not ok")
	}

	fmt.Fprintln(os.Stdout, "Purge cache success, wait 45 second")
	time.Sleep(purgeWait)
	return nil
}
