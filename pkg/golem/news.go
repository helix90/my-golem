package golem

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The news SRAIX handler reads headlines from RSS and Atom feeds. Its URL
// template is the list of feeds, separated by commas, e.g. ${NEWS_FEEDS};
// an entry may name its source, "BBC=https://feeds.bbci.co.uk/news/rss.xml",
// otherwise the feed's own title names it.
//
// Operation headlines returns the newest headlines, taking each feed's in
// turn so every source is heard: the param count says how many (default
// 5), and the input, if not "all", keeps only those mentioning it ("news
// about Lisbon"). It sets news_status ("found" or "none"), news_headlines
// (one "• headline — source" line each, starting with a line break),
// news_block (the same after "Headlines:", for the daily briefing), news_gap
// (a blank line to put before it, since <srai> trims its result), news_links (a <button> linking to each story) and news_about
// (the topic, without punctuation). Feeds are kept for
// newsCacheTime, and a feed that fails is left out; when they all fail it
// is an error, so <sraix> gives the service's fallback.

// newsCacheTime is how long a feed is kept before it is fetched again
var newsCacheTime = 10 * time.Minute

// newsMaxCount bounds the headlines asked for
const newsMaxCount = 10

type newsItem struct {
	title, link, source string
	published           time.Time
}

type newsFeed struct {
	title   string
	items   []newsItem
	fetched time.Time
}

var newsCache = struct {
	sync.Mutex
	feeds map[string]newsFeed
}{feeds: map[string]newsFeed{}}

func (sm *SRAIXManager) sendNews(config *SRAIXConfig, input string, params map[string]string) (sraixResponse, error) {
	list, _, err := sm.substituteURLTemplate(config.URLTemplate, "", params, config.Headers)
	if err != nil {
		return sraixResponse{}, err
	}
	type source struct{ name, url string }
	var sources []source
	for _, entry := range strings.Split(list, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name := ""
		if i := strings.Index(entry, "=http"); i > 0 {
			name, entry = strings.TrimSpace(entry[:i]), strings.TrimSpace(entry[i+1:])
		}
		sources = append(sources, source{name, entry})
	}
	if len(sources) == 0 {
		return sraixResponse{}, fmt.Errorf("no news feeds configured")
	}

	count := 5
	if n, err := strconv.Atoi(strings.TrimSpace(params["count"])); err == nil && n > 0 {
		count = n
	}
	if count > newsMaxCount {
		count = newsMaxCount
	}
	about := strings.TrimSpace(strings.Trim(strings.TrimSpace(input), "?!.\"'"))
	if lower := strings.ToLower(about); lower == "all" || lower == "news" || lower == "headlines" {
		about = ""
	}

	timeout := time.Duration(config.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// Fetch the feeds at once
	feeds := make([]newsFeed, len(sources))
	errs := make([]error, len(sources))
	var wg sync.WaitGroup
	for i, src := range sources {
		wg.Add(1)
		go func(i int, url string) {
			defer wg.Done()
			feeds[i], errs[i] = sm.newsFeed(ctx, config, params, url)
		}(i, src.url)
	}
	wg.Wait()

	var queues [][]newsItem
	failed := 0
	for i, feed := range feeds {
		if errs[i] != nil {
			failed++
			if sm.verbose {
				sm.logger.Printf("News feed %s: %v", sources[i].url, errs[i])
			}
			continue
		}
		name := sources[i].name
		if name == "" {
			name = newsSourceName(feed.title)
		}
		var queue []newsItem
		for _, item := range feed.items {
			if about != "" && !newsMentions(item.title, strings.ToLower(about)) {
				continue
			}
			item.source = name
			queue = append(queue, item)
		}
		queues = append(queues, queue)
	}
	if failed == len(sources) {
		return sraixResponse{}, fmt.Errorf("no news feed could be read: %v", errs[0])
	}

	// Each feed's newest in turn
	var chosen []newsItem
	seen := map[string]bool{}
	for round := 0; len(chosen) < count; round++ {
		added := false
		for _, queue := range queues {
			if round < len(queue) && len(chosen) < count {
				key := strings.ToLower(queue[round].title)
				if !seen[key] {
					seen[key] = true
					chosen = append(chosen, queue[round])
				}
				added = true
			}
		}
		if !added {
			break
		}
	}
	if len(chosen) == 0 {
		return sraixResponse{text: "NONE", set: map[string]string{"news_status": "none", "news_headlines": "", "news_links": "", "news_block": "", "news_gap": "", "news_about": about}}, nil
	}
	var lines, links strings.Builder
	for _, item := range chosen {
		lines.WriteString("\n• " + item.title)
		if item.source != "" {
			lines.WriteString(" — " + item.source)
		}
		if item.link != "" {
			label := item.title
			if utf8.RuneCountInString(label) > 40 {
				label = strings.TrimSpace(string([]rune(label)[:39])) + "…"
			}
			fmt.Fprintf(&links, "<button><text>%s</text><url>%s</url></button>", html.EscapeString(label), html.EscapeString(item.link))
		}
	}
	return sraixResponse{text: lines.String(), set: map[string]string{
		"news_status": "found", "news_headlines": lines.String(), "news_links": links.String(),
		"news_block": "Headlines:" + lines.String(), "news_gap": "\n\n", "news_about": about,
	}}, nil
}

// newsMentions reports whether a headline mentions every word of about
func newsMentions(title, about string) bool {
	lower := strings.ToLower(title)
	for _, word := range strings.Fields(about) {
		if !strings.Contains(lower, word) {
			return false
		}
	}
	return true
}

var newsTitleTailRe = regexp.MustCompile(`(?i)(?:\s+[-–—|]|:)\s+(?:home|homepage|front page|top stories|latest|news|world|rss|headlines)(?:\s+[-–—|:]\s+.*)?$`)

// newsSourceName shortens a feed's title: "BBC News - Home" is "BBC News"
func newsSourceName(title string) string {
	title = strings.TrimSpace(title)
	if short := newsTitleTailRe.ReplaceAllString(title, ""); short != "" {
		return short
	}
	return title
}

// newsFeed returns a feed, from the cache when it was fetched recently
func (sm *SRAIXManager) newsFeed(ctx context.Context, config *SRAIXConfig, params map[string]string, url string) (newsFeed, error) {
	newsCache.Lock()
	cached, ok := newsCache.feeds[url]
	newsCache.Unlock()
	if ok && time.Since(cached.fetched) < newsCacheTime {
		return cached, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return newsFeed{}, err
	}
	if err := sm.setHeaders(req, config, "", params); err != nil {
		return newsFeed{}, err
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "golem-aiml-bot/1.0")
	}
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml;q=0.9, */*;q=0.8")
	resp, err := sm.client.Do(req)
	if err != nil {
		return newsFeed{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSRAIXResponseSize+1))
	if err != nil {
		return newsFeed{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return newsFeed{}, fmt.Errorf("replied %s", resp.Status)
	}
	feed, err := parseNewsFeed(data)
	if err != nil {
		return newsFeed{}, err
	}
	feed.fetched = time.Now()
	newsCache.Lock()
	newsCache.feeds[url] = feed
	newsCache.Unlock()
	return feed, nil
}

// feedXML reads RSS 2.0 (<rss><channel><item>), RSS 1.0 (<rdf:RDF> with
// <item>s beside the <channel>) and Atom (<feed><entry>)
type feedXML struct {
	XMLName xml.Name
	Title   string        `xml:"title"`
	Channel *feedChannel  `xml:"channel"`
	Items   []feedItemXML `xml:"item"`
	Entries []feedItemXML `xml:"entry"`
}

type feedChannel struct {
	Title string        `xml:"title"`
	Items []feedItemXML `xml:"item"`
}

type feedItemXML struct {
	Title string `xml:"title"`
	Link  []struct {
		Href string `xml:"href,attr"`
		Rel  string `xml:"rel,attr"`
		Text string `xml:",chardata"`
	} `xml:"link"`
	GUID      string `xml:"guid"`
	PubDate   string `xml:"pubDate"`
	Date      string `xml:"date"`
	Published string `xml:"published"`
	Updated   string `xml:"updated"`
}

var newsTagRe = regexp.MustCompile(`<[^>]+>`)

// parseNewsFeed reads a feed's title and items, newest first as the feed
// lists them
func parseNewsFeed(data []byte) (newsFeed, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = false
	decoder.Entity = xml.HTMLEntity
	decoder.CharsetReader = func(label string, input io.Reader) (io.Reader, error) {
		switch strings.ToLower(label) {
		case "utf-8", "utf8", "us-ascii", "ascii":
			return input, nil
		case "iso-8859-1", "latin1", "latin-1", "windows-1252", "cp1252":
			raw, err := io.ReadAll(input)
			if err != nil {
				return nil, err
			}
			runes := make([]rune, len(raw))
			for i, b := range raw {
				runes[i] = rune(b)
			}
			return strings.NewReader(string(runes)), nil
		}
		return nil, fmt.Errorf("unsupported charset %s", label)
	}
	var raw feedXML
	if err := decoder.Decode(&raw); err != nil {
		return newsFeed{}, fmt.Errorf("not an RSS or Atom feed: %v", err)
	}
	feed := newsFeed{title: raw.Title}
	items := raw.Entries
	if raw.Channel != nil {
		if feed.title == "" {
			feed.title = raw.Channel.Title
		}
		items = append(raw.Channel.Items, items...)
	}
	items = append(items, raw.Items...)
	if len(items) == 0 && raw.Channel == nil && raw.XMLName.Local != "feed" {
		return newsFeed{}, fmt.Errorf("not an RSS or Atom feed")
	}
	feed.title = cleanNewsText(feed.title)
	for _, it := range items {
		title := cleanNewsText(it.Title)
		if title == "" {
			continue
		}
		item := newsItem{title: title}
		for _, l := range it.Link {
			switch {
			case l.Href != "" && (l.Rel == "" || l.Rel == "alternate"):
				item.link = l.Href
			case strings.TrimSpace(l.Text) != "" && item.link == "":
				item.link = strings.TrimSpace(l.Text)
			}
			if item.link != "" {
				break
			}
		}
		if item.link == "" && strings.HasPrefix(it.GUID, "http") {
			item.link = strings.TrimSpace(it.GUID)
		}
		for _, d := range []string{it.PubDate, it.Published, it.Date, it.Updated} {
			if t, ok := parseNewsDate(d); ok {
				item.published = t
				break
			}
		}
		feed.items = append(feed.items, item)
	}
	return feed, nil
}

// cleanNewsText removes markup and spare white space from a feed's text
func cleanNewsText(s string) string {
	s = newsTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.Join(strings.Fields(s), " ")
}

func parseNewsDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC3339, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST", "2006-01-02T15:04:05Z07:00", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
