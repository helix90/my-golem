package golem

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeFeeds serves the feeds in testdata/news by name, counting requests
type fakeFeeds struct {
	mu       sync.Mutex
	requests map[string]int
	broken   map[string]bool
}

func (f *fakeFeeds) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	f.mu.Lock()
	f.requests[name]++
	broken := f.broken[name]
	f.mu.Unlock()
	data, err := os.ReadFile(filepath.Join("testdata", "news", name))
	if err != nil || broken {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/rss+xml")
	w.Write(data)
}

func newNewsBot(t *testing.T, feeds ...string) (*Golem, *ChatSession, *fakeFeeds) {
	t.Helper()
	newsCache.Lock()
	newsCache.feeds = map[string]newsFeed{}
	newsCache.Unlock()
	f := &fakeFeeds{requests: map[string]int{}, broken: map[string]bool{}}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	var urls []string
	for _, feed := range feeds {
		if name, file, ok := strings.Cut(feed, "="); ok {
			urls = append(urls, name+"="+server.URL+"/"+file)
		} else {
			urls = append(urls, server.URL+"/"+feed)
		}
	}
	t.Setenv("NEWS_FEEDS", strings.Join(urls, ", "))
	g := newTestdataBot(t, filepath.Join(t.TempDir(), "users.json"))
	return g, telegramSession(g, "111"), f
}

func TestParseNewsFeeds(t *testing.T) {
	for file, want := range map[string]struct {
		title  string
		first  newsItem
		length int
	}{
		"bbc.xml":    {"BBC News - Home", newsItem{title: "Storm brings heavy rain to Lisbon and Porto", link: "https://www.bbc.co.uk/news/articles/storm"}, 3},
		"verge.xml":  {"The Verge", newsItem{title: "A phone that folds three times", link: "https://www.theverge.com/phone"}, 3},
		"rdf.xml":    {"Local Gazette | Front Page", newsItem{title: "Winter fair opens on Saturday", link: "https://example.org/fair"}, 1},
		"latin1.xml": {"Café Daily", newsItem{title: "Café opens in São Paulo", link: "https://example.net/cafe"}, 1},
	} {
		data, err := os.ReadFile(filepath.Join("testdata", "news", file))
		if err != nil {
			t.Fatal(err)
		}
		feed, err := parseNewsFeed(data)
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		if feed.title != want.title || len(feed.items) != want.length {
			t.Errorf("%s: %q, %d items", file, feed.title, len(feed.items))
			continue
		}
		if first := feed.items[0]; first.title != want.first.title || first.link != want.first.link {
			t.Errorf("%s: first %+v", file, first)
		}
	}
	if _, err := parseNewsFeed([]byte("<html><body>Not a feed</body></html>")); err == nil {
		t.Error("an HTML page should not parse as a feed")
	}
	data, _ := os.ReadFile(filepath.Join("testdata", "news", "bbc.xml"))
	feed, _ := parseNewsFeed(data)
	if want := time.Date(2026, 11, 28, 6, 12, 0, 0, time.UTC); !feed.items[0].published.Equal(want) {
		t.Errorf("published %v", feed.items[0].published)
	}
}

func TestNewsSourceName(t *testing.T) {
	for title, want := range map[string]string{
		"BBC News - Home":            "BBC News",
		"Local Gazette | Front Page": "Local Gazette",
		"NPR Topics: News":           "NPR Topics",
		"The Verge":                  "The Verge",
		"Home":                       "Home",
	} {
		if got := newsSourceName(title); got != want {
			t.Errorf("%q = %q, want %q", title, got, want)
		}
	}
}

func TestNewsHeadlines(t *testing.T) {
	g, s, f := newNewsBot(t, "bbc.xml", "Verge=verge.xml", "rdf.xml")

	r := ParseRichResponse(ask(t, g, s, "what's in the news"))
	// Each feed in turn; the repeated "Markets rise" headline once
	want := "Here are the latest headlines:\n" +
		"• Storm brings heavy rain to Lisbon and Porto — BBC News\n" +
		"• A phone that folds three times — Verge\n" +
		"• Winter fair opens on Saturday — Local Gazette\n" +
		"• Markets rise & the pound steadies — BBC News\n" +
		"• Scientists map a new deep-sea reef — BBC News"
	if r.Text != want {
		t.Errorf("headlines:\n%s\nwant\n%s", r.Text, want)
	}
	if len(r.Buttons) != 5 || r.Buttons[0].URL != "https://www.bbc.co.uk/news/articles/storm" || r.Buttons[1].Text != "A phone that folds three times" {
		t.Errorf("buttons: %+v", r.Buttons)
	}
	if strings.HasSuffix(r.Buttons[4].Text, "…") == false && len([]rune(r.Buttons[4].Text)) > 40 {
		t.Errorf("long label: %q", r.Buttons[4].Text)
	}

	// The feeds are kept for a while
	ask(t, g, s, "headlines")
	if f.requests["bbc.xml"] != 1 {
		t.Errorf("bbc.xml fetched %d times", f.requests["bbc.xml"])
	}

	r = ParseRichResponse(ask(t, g, s, "any news about Lisbon?"))
	if r.Text != "Headlines about \"Lisbon\":\n• Storm brings heavy rain to Lisbon and Porto — BBC News\n• Lisbon gets a new tram line — Verge" {
		t.Errorf("about: %q", r.Text)
	}
	if got := ask(t, g, s, "news about unicorns"); got != `I didn't see anything about "unicorns" in the news.` {
		t.Errorf("none: %q", got)
	}
}

func TestNewsWithFailingFeeds(t *testing.T) {
	g, s, f := newNewsBot(t, "bbc.xml", "missing.xml")
	if got := RichText(ask(t, g, s, "headlines")); !strings.HasPrefix(got, "Here are the latest headlines:\n• Storm brings") {
		t.Errorf("one feed failing: %q", got)
	}
	newsCache.Lock()
	newsCache.feeds = map[string]newsFeed{}
	newsCache.Unlock()
	f.mu.Lock()
	f.broken["bbc.xml"] = true
	f.mu.Unlock()
	if got := ask(t, g, s, "headlines"); got != "I can't get the news right now. Are NEWS_FEEDS set up?" {
		t.Errorf("all failing: %q", got)
	}
}

func TestNewsNotConfigured(t *testing.T) {
	t.Setenv("NEWS_FEEDS", "")
	g := newTestdataBot(t, filepath.Join(t.TempDir(), "users.json"))
	if got := ask(t, g, g.CreateSession("x"), "what is the news"); got != "I can't get the news right now. Are NEWS_FEEDS set up?" {
		t.Errorf("got %q", got)
	}
}

func TestBriefingHeadlines(t *testing.T) {
	g, s, _ := newNewsBot(t, "bbc.xml", "verge.xml")
	g.clock = func() time.Time { return time.Date(2026, 11, 28, 7, 0, 0, 0, time.Local) }
	r := ParseRichResponse(ask(t, g, s, "daily briefing"))
	want := "Headlines:\n• Storm brings heavy rain to Lisbon and Porto — BBC News\n• A phone that folds three times — The Verge\n• Markets rise & the pound steadies — BBC News"
	if !strings.HasPrefix(r.Text, "Good morning! Today is Saturday, November 28.") || !strings.HasSuffix(r.Text, "\n\n"+want) {
		t.Errorf("briefing:\n%s", r.Text)
	}
	if len(r.Buttons) != 3 {
		t.Errorf("buttons: %+v", r.Buttons)
	}

	if got := ask(t, g, s, "no news in my briefing"); got != "Okay, I'll leave the headlines out of your briefing." {
		t.Errorf("off: %q", got)
	}
	if r = ParseRichResponse(ask(t, g, s, "brief me")); strings.Contains(r.Text, "Headlines") || len(r.Buttons) != 0 {
		t.Errorf("briefing without news: %+v", r)
	}
	ask(t, g, s, "add the news to my briefing")
	if got := RichText(ask(t, g, s, "brief me")); !strings.Contains(got, "Headlines:") {
		t.Errorf("news back: %q", got)
	}
}

func TestBriefingWithoutNewsFeeds(t *testing.T) {
	t.Setenv("NEWS_FEEDS", "")
	g := newTestdataBot(t, filepath.Join(t.TempDir(), "users.json"))
	got := ParseRichResponse(ask(t, g, telegramSession(g, "111"), "daily briefing"))
	if strings.Contains(got.Text, "news") || strings.Contains(got.Text, "Headlines") || !reflect.DeepEqual(got.Buttons, []RichButton(nil)) {
		t.Errorf("briefing mentions news: %+v", got)
	}
}
