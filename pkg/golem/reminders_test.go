package golem

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// reminderTestNow is a Tuesday afternoon
var reminderTestNow = time.Date(2026, 11, 24, 14, 30, 0, 0, time.Local)

func TestParseReminderText(t *testing.T) {
	at := func(day, hour, minute int) time.Time {
		return time.Date(2026, 11, day, hour, minute, 0, 0, time.Local)
	}
	tests := []struct {
		text  string
		task  string
		due   time.Time
		daily bool
		err   string
	}{
		{text: "to call mom at 5pm", task: "call mom", due: at(24, 17, 0)},
		{text: "call mom at 5pm", task: "call mom", due: at(24, 17, 0)},
		{text: "at 5pm to call Mom", task: "call Mom", due: at(24, 17, 0)},
		{text: "in 20 minutes to stretch", task: "stretch", due: reminderTestNow.Add(20 * time.Minute)},
		{text: "to stretch in an hour", task: "stretch", due: reminderTestNow.Add(time.Hour)},
		{text: "in 2 days to pay rent", task: "pay rent", due: reminderTestNow.AddDate(0, 0, 2)},
		{text: "tomorrow at 9am to take the bins out", task: "take the bins out", due: at(25, 9, 0)},
		{text: "on friday to buy flowers", task: "buy flowers", due: at(27, 9, 0)},
		{text: "at 10am to water plants", task: "water plants", due: at(25, 10, 0)}, // 10am today has passed
		{text: "every day at 8am to take vitamins", task: "take vitamins", due: at(25, 8, 0), daily: true},
		{text: "to call mom", task: "call mom", err: "no time given"},
		{text: "today at 9am to call mom", task: "call mom", err: "that time is in the past"},
	}
	for _, tt := range tests {
		task, due, daily, err := parseReminderText(tt.text, reminderTestNow)
		if tt.err != "" {
			if err == nil || err.Error() != tt.err {
				t.Errorf("%q: err = %v, want %q", tt.text, err, tt.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", tt.text, err)
			continue
		}
		if task != tt.task || !due.Equal(tt.due) || daily != tt.daily {
			t.Errorf("%q = (%q, %v, %v), want (%q, %v, %v)", tt.text, task, due, daily, tt.task, tt.due, tt.daily)
		}
	}
}

func newReminderTestBot(t *testing.T, path string) (*Golem, *ReminderStore) {
	t.Helper()
	g := newTestdataBot(t, filepath.Join(t.TempDir(), "users.json"))
	store, err := OpenReminderStore(path)
	if err != nil {
		t.Fatal(err)
	}
	g.SetReminderStore(store)
	g.sraixMgr.now = func() time.Time { return reminderTestNow }
	return g, store
}

func reminderSession(g *Golem, user, chat string) *ChatSession {
	s := telegramSession(g, user)
	s.Variables["telegram_chat"] = chat
	return s
}

func TestRemindersThroughAIML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reminders.json")
	g, store := newReminderTestBot(t, path)
	s := reminderSession(g, "111", "5001")

	steps := []struct{ input, want string }{
		{"what are my reminders", "don't have any reminders"},
		{"remind me to call mom at 5pm", "remind you to call mom today at 5 PM"},
		{"Remind me in 20 minutes to stretch", "remind you to stretch today at 2:50 PM"},
		{"set a timer for 10 minutes", "remind you to check the timer today at 2:40 PM"},
		{"remind me every day at 8am to take vitamins", "take vitamins every day at 8 AM"},
		{"remind me to call mom", "When should I remind you?"},
		{"show my reminders", "1. check the timer, today at 2:40 PM\n2. stretch, today at 2:50 PM\n3. call mom, today at 5 PM\n4. take vitamins, every day at 8 AM"},
		{"cancel the timer", "Deleted the reminder to check the timer"},
		{"delete reminder 1", "Deleted the reminder to stretch"},
		{"delete reminder mom", "Deleted the reminder to call mom"},
		{"delete reminder 7", "couldn't find that reminder"},
		{"send me a daily briefing at 7am", "briefing every day at 7 AM, starting tomorrow"},
	}
	for _, step := range steps {
		if got := ask(t, g, s, step.input); !strings.Contains(got, step.want) {
			t.Errorf("%q:\n got  %q\n want %q", step.input, got, step.want)
		}
	}

	// Another user sees none of them
	if got := ask(t, g, reminderSession(g, "222", "5002"), "show my reminders"); !strings.Contains(got, "don't have any") {
		t.Errorf("another user: %q", got)
	}

	// Due tomorrow at 8: the vitamins (moved to the next day) and not the
	// briefing, which was at 7 and has moved on too
	due, err := store.TakeDue(time.Date(2026, 11, 25, 8, 0, 30, 0, time.Local))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 2 || due[0].Chat != "5001" {
		t.Fatalf("due = %+v", due)
	}
	left := store.List("111", true)
	if len(left) != 2 {
		t.Fatalf("daily reminders should remain, got %+v", left)
	}
	for _, r := range left {
		if !r.Due.After(time.Date(2026, 11, 25, 8, 0, 30, 0, time.Local)) || r.Due.Day() != 26 {
			t.Errorf("%s not moved to the next day: %v", r.Text, r.Due)
		}
	}

	// Reminders survive a restart
	reopened, err := OpenReminderStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(reopened.List("111", true)); got != 2 {
		t.Errorf("after reopening: %d reminders, want 2", got)
	}

	if got := ask(t, g, s, "stop my daily briefing"); !strings.Contains(got, "stopped your daily briefing") {
		t.Errorf("stop: %q", got)
	}
	if got := ask(t, g, s, "stop my daily briefing"); !strings.Contains(got, "don't have a daily briefing") {
		t.Errorf("stop again: %q", got)
	}
}

func TestRemindersNeedTelegram(t *testing.T) {
	g, _ := newReminderTestBot(t, filepath.Join(t.TempDir(), "reminders.json"))
	if got := ask(t, g, g.CreateSession("cli"), "remind me to call mom at 5pm"); !strings.Contains(got, "only work in the Telegram chat") {
		t.Errorf("got %q", got)
	}
}

func TestDailyBriefing(t *testing.T) {
	g, _ := newReminderTestBot(t, filepath.Join(t.TempDir(), "reminders.json"))
	s := reminderSession(g, "111", "5001")
	ask(t, g, s, "my name is Alice")

	// The greeting follows the time of day (timeofday.map)
	for hour, greeting := range map[int]string{
		8: "Good morning, Alice!", 14: "Good afternoon, Alice!", 19: "Good evening, Alice!",
		23: "Hello, Alice!", 4: "Hello, Alice!", 5: "Good morning, Alice!",
	} {
		at := time.Date(2026, 11, 24, hour, 30, 0, 0, time.Local)
		if hour == 4 {
			at = at.Add(29 * time.Minute) // 4:59, the last minute of night
		}
		g.clock = func() time.Time { return at }
		got := ask(t, g, s, "daily briefing")
		if !strings.HasPrefix(got, greeting+" Today is Tuesday, November 24.") {
			t.Errorf("at %s: %q, want it to start %q", at.Format("15:04"), got, greeting)
		}
		// No calendar or location is set up, so neither is mentioned
		for _, unwanted := range []string{"calendar right now", "trouble", "location", "rephrase"} {
			if strings.Contains(got, unwanted) {
				t.Errorf("briefing mentions %q: %q", unwanted, got)
			}
		}
	}

	// Without a name
	g.clock = func() time.Time { return time.Date(2026, 11, 24, 15, 0, 0, 0, time.Local) }
	if got := ask(t, g, reminderSession(g, "222", "5002"), "brief me"); !strings.HasPrefix(got, "Good afternoon! Today is") {
		t.Errorf("no name: %q", got)
	}
}

// A daily reminder saved while the bot ran in UTC (07:00Z) is due at 7 AM
// in the zone the bot runs in now, and stays at 7 AM across a daylight
// saving change
func TestDailyReminderFollowsTheTimeZone(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip("no time zone data")
	}
	path := filepath.Join(t.TempDir(), "reminders.json")
	// As saved by an earlier version, with no "at"
	if err := os.WriteFile(path, []byte(`[{"id":"b1","user":"111","chat":"5001","input":"DAILY BRIEFING","text":"daily briefing","due":"2026-11-29T07:00:00Z","repeat":"daily","created":"2026-11-27T04:10:00Z"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenReminderStore(path)
	if err != nil {
		t.Fatal(err)
	}
	// 07:30 UTC is 11:30 PM in Los Angeles: not due
	if due, _ := store.TakeDue(time.Date(2026, 11, 29, 7, 30, 0, 0, time.UTC).In(la)); len(due) != 0 {
		t.Fatalf("sent at 07:00 UTC: %+v", due)
	}
	// 7 AM in Los Angeles
	due, err := store.TakeDue(time.Date(2026, 11, 29, 7, 0, 30, 0, la))
	if err != nil || len(due) != 1 {
		t.Fatalf("not sent at 7 AM Pacific: %+v %v", due, err)
	}
	next := store.List("111", true)[0]
	if next.At != "07:00" || !next.Due.Equal(time.Date(2026, 11, 30, 7, 0, 0, 0, la)) {
		t.Errorf("next: %+v", next)
	}

	// Across the spring change (March 8, 2027) it stays at 7 AM local time
	store.mu.Lock()
	store.reminders[0].Due = time.Date(2027, 3, 7, 7, 0, 0, 0, la)
	store.mu.Unlock()
	store.TakeDue(time.Date(2027, 3, 7, 7, 1, 0, 0, la))
	if got := store.List("111", true)[0].Due.In(la); got.Hour() != 7 || got.Day() != 8 {
		t.Errorf("after the change: %v", got)
	}

	// Reopened, the reminder keeps its time of day
	reopened, err := OpenReminderStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if r := reopened.List("111", true)[0]; r.At != "07:00" {
		t.Errorf("reopened: %+v", r)
	}
}

func TestBriefingStatus(t *testing.T) {
	g, _ := newReminderTestBot(t, filepath.Join(t.TempDir(), "reminders.json"))
	s := reminderSession(g, "111", "5001")
	if got := ask(t, g, s, "when is my briefing"); !strings.Contains(got, "You don't have a daily briefing") {
		t.Errorf("none: %q", got)
	}
	ask(t, g, s, "send me a daily briefing at 7am")
	if got := ask(t, g, s, "when is my briefing"); got != "Your daily briefing is every day at 7 AM; the next one is tomorrow at 7 AM." {
		t.Errorf("status: %q", got)
	}
	if got := ask(t, g, s, "show my reminders"); got != "You don't have any reminders. Your daily briefing is every day at 7 AM." {
		t.Errorf("list: %q", got)
	}
	ask(t, g, s, "remind me to call mom at 5pm")
	if got := ask(t, g, s, "show my reminders"); got != "Your reminders:\n1. call mom, today at 5 PM\nYour daily briefing is every day at 7 AM." {
		t.Errorf("list with a reminder: %q", got)
	}
}

func TestRemindersWithPartsOfTheDay(t *testing.T) {
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 11, day, hour, minute, 0, 0, time.Local) }
	// reminderTestNow is Tuesday November 24 at 2:30 PM
	for text, want := range map[string]struct {
		task string
		due  time.Time
	}{
		"in an hour to change the laundry":         {"change the laundry", at(24, 15, 30)},
		"tomorrow afternoon to renew my tabs":      {"renew my tabs", at(25, 14, 0)},
		"to renew my tabs tomorrow afternoon":      {"renew my tabs", at(25, 14, 0)},
		"this evening to call mom":                 {"call mom", at(24, 18, 0)},
		"tomorrow morning to take the bins out":    {"take the bins out", at(25, 9, 0)},
		"tonight to lock the shed":                 {"lock the shed", at(24, 20, 0)},
		"on Friday afternoon to pay rent":          {"pay rent", at(27, 14, 0)},
		"Friday night to book a table":             {"book a table", at(27, 20, 0)},
		"tomorrow night to put the bins out":       {"put the bins out", at(25, 20, 0)},
		"at lunchtime to eat":                      {"eat", at(25, 12, 0)}, // noon today has passed
		"in half an hour to check the oven":        {"check the oven", at(24, 15, 0)},
		"in an hour and a half to leave":           {"leave", at(24, 16, 0)},
		"in the morning to water the plants":       {"water the plants", at(25, 9, 0)},
		"in the evening to call Sam":               {"call Sam", at(24, 18, 0)},
		"by the end of the day to send the report": {"send the report", at(24, 17, 0)},
		"to call the morning show at 5pm":          {"call the morning show", at(24, 17, 0)},
	} {
		task, due, _, err := parseReminderText(text, reminderTestNow)
		if err != nil || task != want.task || !due.Equal(want.due) {
			t.Errorf("%q = %q at %v (%v), want %q at %v", text, task, due, err, want.task, want.due)
		}
	}
	if _, _, _, err := parseReminderText("this morning to water the plants", reminderTestNow); err == nil || err.Error() != "that time is in the past" {
		t.Errorf("this morning at 2:30 PM: %v", err)
	}
	if _, due, daily, _ := parseReminderText("every day at lunchtime to walk", reminderTestNow); !daily || due.Hour() != 12 {
		t.Errorf("daily at lunchtime: %v %v", due, daily)
	}
}

func TestBriefingListsTodaysReminders(t *testing.T) {
	g, _ := newReminderTestBot(t, filepath.Join(t.TempDir(), "reminders.json"))
	g.clock = func() time.Time { return reminderTestNow }
	s := reminderSession(g, "111", "5001")
	if got := ask(t, g, s, "brief me"); strings.Contains(got, "Reminders today") {
		t.Errorf("no reminders: %q", got)
	}
	ask(t, g, s, "remind me this evening to call mom")
	ask(t, g, s, "remind me in an hour to change the laundry")
	ask(t, g, s, "remind me tomorrow afternoon to renew my tabs")
	ask(t, g, s, "remind me every day at 9pm to take vitamins")
	ask(t, g, s, "send me a daily briefing at 7am")
	got := ask(t, g, s, "brief me")
	if !strings.Contains(got, "Reminders today: change the laundry at 3:30 PM, call mom at 6 PM and take vitamins at 9 PM.") || strings.Contains(got, "renew") || strings.Contains(got, "daily briefing at") {
		t.Errorf("briefing: %q", got)
	}
	// Elsewhere than Telegram there are no reminders to list
	if got := ask(t, g, g.CreateSession("cli"), "brief me"); strings.Contains(got, "Reminders") || strings.Contains(got, "NONE") || strings.Contains(got, "Telegram") {
		t.Errorf("cli: %q", got)
	}
}
