package golem

import (
	"path/filepath"
	"testing"
	"time"
)

func TestWhatIsMyTimeZone(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip("no time zone data")
	}
	g := newTestdataBot(t, filepath.Join(t.TempDir(), "users.json"))
	s := g.CreateSession("tz")

	g.clock = func() time.Time { return time.Date(2026, 11, 29, 9, 15, 0, 0, la) }
	want := "I'm using PST (UTC-08:00): it's 9:15 AM on Sunday, November 29 here. Reminders, the daily briefing and calendar times use it."
	for _, input := range []string{"what is my time zone", "what's my timezone?", "what time zone are you in", "timezone"} {
		if got := ask(t, g, s, input); got != want {
			t.Errorf("%q:\n got  %q\n want %q", input, got, want)
		}
	}
	// In summer, daylight time
	g.clock = func() time.Time { return time.Date(2027, 7, 4, 18, 0, 0, 0, la) }
	if got := ask(t, g, s, "what is my time zone"); got != "I'm using PDT (UTC-07:00): it's 6:00 PM on Sunday, July 4 here. Reminders, the daily briefing and calendar times use it." {
		t.Errorf("summer: %q", got)
	}
	// Without TZ the bot runs in UTC, and says how to change it
	g.clock = func() time.Time { return time.Date(2026, 11, 29, 17, 15, 0, 0, time.UTC) }
	if got := ask(t, g, s, "what is my time zone"); got != "I'm using UTC (UTC+00:00): it's 5:15 PM on Sunday, November 29 here. Reminders, the daily briefing and calendar times use it. If that isn't your time zone, ask the bot's owner to set TZ." {
		t.Errorf("UTC: %q", got)
	}
	// It can't be changed from the chat
	g.clock = func() time.Time { return time.Date(2026, 11, 29, 9, 15, 0, 0, la) }
	if got := ask(t, g, s, "set my time zone to Europe/London"); got != "I can't change my time zone from the chat; the bot's owner sets it (TZ). "+want {
		t.Errorf("set: %q", got)
	}
}
