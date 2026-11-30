package golem

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Reminders: the bot keeps them in a ReminderStore and a scheduler hands each
// one, when it is due, to a delivery function the app provides (the Telegram
// bot sends it to the chat it was set in). AIML reaches them through SRAIX
// services with handler "reminders", whose operation is one of:
//
//	add          - "call mom at 5pm", "in 20 minutes to stretch",
//	               "every day at 8am to take vitamins"
//	list         - the user's reminders, numbered
//	delete       - deletes the reminder the input names, by number or text
//	briefing     - sends the user's daily briefing at the time the input
//	               gives, e.g. "7am"; the app delivers it by answering the
//	               input DAILY BRIEFING
//	briefing_off - stops the daily briefing
//	briefing_status - says when the daily briefing is
//	today        - the rest of today's reminders, as a phrase ("renew my
//	               tabs at 2 PM and change the laundry at 4:30 PM"), for the
//	               briefing; "" when there are none
//
// A daily reminder (and the briefing) keeps its time of day ("07:00") and
// is due then in the bot's time zone (TZ), so it stays at 7 AM across
// daylight saving changes and when TZ is changed.
//
// The services take two params: user (the user's ID, e.g. the telegram_user
// predicate) and chat (where to deliver, e.g. telegram_chat). The handler's
// replies are meant to be shown as they are.

// Reminder is one reminder, or the daily briefing
type Reminder struct {
	ID   string `json:"id"`
	User string `json:"user"`
	Chat string `json:"chat"`
	// Text is what to remind the user of
	Text string `json:"text,omitempty"`
	// Input, when set, is answered by the bot in the user's session at the
	// due time, and the answer delivered instead of Text
	Input  string    `json:"input,omitempty"`
	Due    time.Time `json:"due"`
	Repeat string    `json:"repeat,omitempty"` // "" or "daily"
	// At is the time of day of a daily reminder ("07:00"), in whatever time
	// zone the bot runs in: Due is worked out from it, so a daily reminder
	// keeps its time of day when the clocks change or TZ is changed
	At      string    `json:"at,omitempty"`
	Created time.Time `json:"created"`
}

// dueIn returns when a reminder is due in the zone loc. A daily one is at
// its time of day on the day it is next due: one saved at 07:00 UTC is due
// at 7 AM in loc that day. Others are due when they were set for.
func (r Reminder) dueIn(loc *time.Location) time.Time {
	if r.Repeat != "daily" {
		return r.Due
	}
	at := r.At
	if at == "" {
		at = r.Due.Format("15:04") // saved before At, in its own zone
	}
	clock, err := time.Parse("15:04", at)
	if err != nil {
		return r.Due
	}
	day := r.Due // the date it is next due, as saved
	return time.Date(day.Year(), day.Month(), day.Day(), clock.Hour(), clock.Minute(), 0, 0, loc)
}

// nextDaily moves a daily reminder past now, keeping its time of day in
// now's zone
func (r *Reminder) nextDaily(now time.Time) {
	if r.At == "" {
		r.At = r.Due.Format("15:04")
	}
	due := r.dueIn(now.Location())
	for !due.After(now) {
		due = time.Date(due.Year(), due.Month(), due.Day()+1, due.Hour(), due.Minute(), 0, 0, now.Location())
	}
	r.Due = due
}

// BriefingInput is the input a daily briefing reminder answers
const BriefingInput = "DAILY BRIEFING"

// ReminderStore keeps reminders in a JSON file
type ReminderStore struct {
	mu        sync.Mutex
	path      string
	reminders []Reminder
}

// OpenReminderStore opens the reminders kept in the file at path, which is
// created when the first reminder is added
func OpenReminderStore(path string) (*ReminderStore, error) {
	store := &ReminderStore{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read reminders: %v", err)
	}
	if err := json.Unmarshal(data, &store.reminders); err != nil {
		return nil, fmt.Errorf("failed to parse reminders %s: %v", path, err)
	}
	return store, nil
}

// Add saves a reminder, giving it an ID
func (rs *ReminderStore) Add(r Reminder) (Reminder, error) {
	if r.User == "" || r.Chat == "" {
		return Reminder{}, fmt.Errorf("a reminder needs a user and a chat")
	}
	id := make([]byte, 6)
	if _, err := rand.Read(id); err != nil {
		return Reminder{}, err
	}
	r.ID = hex.EncodeToString(id)
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.reminders = append(rs.reminders, r)
	return r, rs.save()
}

// List returns a user's reminders in the order they are due. With
// briefings false, the daily briefing is left out.
func (rs *ReminderStore) List(user string, briefings bool) []Reminder {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	var list []Reminder
	for _, r := range rs.reminders {
		if r.User == user && (briefings || r.Input != BriefingInput) {
			list = append(list, r)
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		return list[i].dueIn(time.Local).Before(list[j].dueIn(time.Local))
	})
	return list
}

// Delete removes a reminder. It reports whether it existed.
func (rs *ReminderStore) Delete(id string) (bool, error) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	for i, r := range rs.reminders {
		if r.ID == id {
			rs.reminders = append(rs.reminders[:i], rs.reminders[i+1:]...)
			return true, rs.save()
		}
	}
	return false, nil
}

// TakeDue returns the reminders due at now and updates the store: a
// one-time reminder is removed and a daily one moves to its next time
func (rs *ReminderStore) TakeDue(now time.Time) ([]Reminder, error) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	var due []Reminder
	kept := rs.reminders[:0]
	for _, r := range rs.reminders {
		if r.dueIn(now.Location()).After(now) {
			kept = append(kept, r)
			continue
		}
		due = append(due, r)
		if r.Repeat == "daily" {
			r.nextDaily(now)
			kept = append(kept, r)
		}
	}
	rs.reminders = kept
	if len(due) == 0 {
		return nil, nil
	}
	return due, rs.save()
}

// Run checks for due reminders every interval until ctx ends, passing each
// to deliver
func (rs *ReminderStore) Run(ctx context.Context, interval time.Duration, deliver func(Reminder)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		due, err := rs.TakeDue(time.Now())
		if err != nil {
			fmt.Fprintf(os.Stderr, "reminders: %v\n", err)
		}
		for _, r := range due {
			deliver(r)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// save writes the reminders to the file. The caller must hold rs.mu.
func (rs *ReminderStore) save() error {
	data, err := json.MarshalIndent(rs.reminders, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(rs.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".reminders-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), rs.path)
}

// SetReminderStore lets SRAIX services with handler "reminders" use store
func (g *Golem) SetReminderStore(store *ReminderStore) {
	g.sraixMgr.mu.Lock()
	defer g.sraixMgr.mu.Unlock()
	g.sraixMgr.reminders = store
}

// reminderOperations are the operations of the reminders handler
var reminderOperations = map[string]bool{"add": true, "list": true, "delete": true, "briefing": true, "briefing_off": true, "briefing_status": true, "today": true}

// Parts of the day, as times: "tomorrow afternoon" is tomorrow at 2 PM
var reminderPartsOfDay = map[string]string{
	"morning": "9am", "afternoon": "2pm", "evening": "6pm", "night": "8pm",
}

var (
	// "this/tomorrow/Friday/today/in the" + morning, afternoon, evening, night
	reminderPartOfDayRe = regexp.MustCompile(`(?i)\b(this|today|tomorrow|in\s+the|(?:on\s+)?(?:monday|tuesday|wednesday|thursday|friday|saturday|sunday))\s+(morning|afternoon|evening|night)\b`)
	reminderTonightRe   = regexp.MustCompile(`(?i)\btonight\b`)
	reminderLunchRe     = regexp.MustCompile(`(?i)\b(?:at|around|by)\s+lunch(?:\s*time)?\b`)
	reminderEndOfDayRe  = regexp.MustCompile(`(?i)\b(?:at|by|before)\s+(?:the\s+)?end\s+of\s+(?:the\s+)?(?:day|today)\b`)
	reminderHalfHourRe  = regexp.MustCompile(`(?i)\bin\s+half\s+an\s+hour\b`)
	reminderHourHalfRe  = regexp.MustCompile(`(?i)\bin\s+an\s+hour\s+and\s+a\s+half\b`)
)

// expandPartsOfDay writes parts of the day as times, so that the date
// parser reads them: "tomorrow afternoon" becomes "tomorrow at 2pm", "this
// evening" "today at 6pm", "tonight" "today at 8pm", "at lunchtime" "at
// noon", "by the end of the day" "today at 5pm". "In the morning" is this
// morning if it hasn't passed, else tomorrow morning. A part of the day
// counts only after a day ("the morning show" is left alone).
func expandPartsOfDay(text string, now time.Time) string {
	text = reminderHourHalfRe.ReplaceAllString(text, "in 90 minutes")
	text = reminderHalfHourRe.ReplaceAllString(text, "in 30 minutes")
	text = reminderPartOfDayRe.ReplaceAllStringFunc(text, func(match string) string {
		m := reminderPartOfDayRe.FindStringSubmatch(match)
		day, part := strings.ToLower(strings.Join(strings.Fields(m[1]), " ")), strings.ToLower(m[2])
		at := reminderPartsOfDay[part]
		switch day {
		case "this", "today":
			day = "today"
		case "in the":
			clock, _ := time.Parse("3pm", at)
			if time.Date(now.Year(), now.Month(), now.Day(), clock.Hour(), 0, 0, 0, now.Location()).After(now) {
				day = "today"
			} else {
				day = "tomorrow"
			}
		default:
			day = m[1]
		}
		return day + " at " + at
	})
	text = reminderTonightRe.ReplaceAllString(text, "today at 8pm")
	text = reminderLunchRe.ReplaceAllString(text, "at noon")
	text = reminderEndOfDayRe.ReplaceAllString(text, "today at 5pm")
	return text
}

var (
	reminderInRe    = regexp.MustCompile(`(?i)\bin\s+(an?|one|\d+)\s+(minutes?|mins?|hours?|hrs?|days?)\b`)
	reminderEveryRe = regexp.MustCompile(`(?i)\b(?:every\s*day|daily|each\s+day)\b`)
	reminderLeadRe  = regexp.MustCompile(`(?i)^(?:me\s+)?(?:to|that|about)\s+`)
)

// parseReminderText reads the task and the time of a reminder from text
// such as "call mom at 5pm", "in 20 minutes to stretch", "tomorrow
// afternoon to renew my tabs" or "every day at 8am to take vitamins"
func parseReminderText(text string, now time.Time) (task string, due time.Time, daily bool, err error) {
	text = expandPartsOfDay(strings.TrimSpace(text), now)
	if loc := reminderEveryRe.FindStringIndex(text); loc != nil {
		daily = true
		text = text[:loc[0]] + " " + text[loc[1]:]
	}

	if m := reminderInRe.FindStringSubmatchIndex(text); m != nil && !daily {
		countText := strings.ToLower(text[m[2]:m[3]])
		count := 1
		if n, convErr := strconv.Atoi(countText); convErr == nil {
			count = n
		}
		unit := strings.ToLower(text[m[4]:m[5]])
		switch {
		case strings.HasPrefix(unit, "m"):
			due = now.Add(time.Duration(count) * time.Minute)
		case strings.HasPrefix(unit, "h"):
			due = now.Add(time.Duration(count) * time.Hour)
		default:
			due = now.AddDate(0, 0, count)
		}
		if count <= 0 {
			return "", time.Time{}, false, fmt.Errorf("that time is in the past")
		}
		task = cleanReminderTask(text[:m[0]] + " " + text[m[1]:])
		return task, due.Truncate(time.Second), false, nil
	}

	event, parseErr := parseEventText(text, now)
	if parseErr != nil {
		return "", time.Time{}, false, parseErr
	}
	task = cleanReminderTask(event.summary)
	if event.allDay {
		if cleanEventTitle(text) == event.summary {
			return task, time.Time{}, daily, fmt.Errorf("no time given")
		}
		// A date without a time: the morning of that day
		event.start = time.Date(event.start.Year(), event.start.Month(), event.start.Day(), 9, 0, 0, 0, now.Location())
	}
	due = event.start
	if !due.After(now) {
		if daily {
			due = due.AddDate(0, 0, 1)
		} else {
			return task, time.Time{}, false, fmt.Errorf("that time is in the past")
		}
	}
	return task, due, daily, nil
}

// cleanReminderTask tidies the task of a reminder, e.g. "to call mom" into
// "call mom"
func cleanReminderTask(task string) string {
	task = cleanEventTitle(task)
	if task == "Event" {
		return ""
	}
	return strings.TrimSpace(reminderLeadRe.ReplaceAllString(task, ""))
}

// reminderWhen says when a reminder is due, e.g. "today at 5:00 PM"
func reminderWhen(r Reminder, now time.Time) string {
	when := eventWhen(calendarEvent{start: r.Due}, now, true)
	if r.Repeat == "daily" {
		return "every day at " + clockPhrase(r.dueIn(now.Location()))
	}
	return when
}

// sendReminders performs a reminders service's operation
func (sm *SRAIXManager) sendReminders(config *SRAIXConfig, input string, params map[string]string) (sraixResponse, error) {
	sm.mu.RLock()
	store := sm.reminders
	sm.mu.RUnlock()
	if store == nil {
		return sraixResponse{}, fmt.Errorf("reminders are not set up")
	}
	user, chat := params["user"], params["chat"]
	if user == "" {
		return sraixResponse{}, fmt.Errorf("reminders need the user's ID")
	}
	now := sm.now()
	input = strings.TrimSpace(input)
	reply := func(text string) (sraixResponse, error) { return sraixResponse{text: text}, nil }

	switch config.Operation {
	case "add":
		if chat == "" {
			return sraixResponse{}, fmt.Errorf("reminders need the chat to deliver to")
		}
		task, due, daily, err := parseReminderText(input, now)
		switch {
		case err != nil && err.Error() == "no time given":
			return reply("When should I remind you? Try something like \"remind me to call mom at 5pm\" or \"remind me in 20 minutes to stretch\".")
		case err != nil && err.Error() == "that time is in the past":
			return reply("That time has already passed. When should I remind you?")
		case err != nil:
			return reply("I couldn't work out when you meant: " + err.Error() + ".")
		case task == "":
			return reply("What should I remind you about?")
		}
		r := Reminder{User: user, Chat: chat, Text: task, Due: due, Created: now}
		if daily {
			r.Repeat, r.At = "daily", due.In(now.Location()).Format("15:04")
		}
		if r, err = store.Add(r); err != nil {
			return sraixResponse{}, err
		}
		return reply(fmt.Sprintf("Okay, I'll remind you to %s %s.", task, reminderWhen(r, now)))

	case "list":
		list := store.List(user, false)
		briefing := ""
		for _, r := range store.List(user, true) {
			if r.Input == BriefingInput {
				briefing = "Your daily briefing is " + reminderWhen(r, now) + "."
			}
		}
		if len(list) == 0 {
			if briefing != "" {
				return reply("You don't have any reminders. " + briefing)
			}
			return reply("You don't have any reminders.")
		}
		lines := make([]string, len(list))
		for i, r := range list {
			lines[i] = fmt.Sprintf("%d. %s, %s", i+1, r.Text, reminderWhen(r, now))
		}
		text := "Your reminders:\n" + strings.Join(lines, "\n")
		if briefing != "" {
			text += "\n" + briefing
		}
		return reply(text)

	case "today":
		// The rest of today's reminders, for the daily briefing: "renew my
		// tabs at 2 PM and change the laundry at 4:30 PM", or "" for none
		today := startOfDay(now)
		var items []string
		for _, r := range store.List(user, false) {
			due := r.dueIn(now.Location())
			if due.Before(now) || !startOfDay(due).Equal(today) {
				continue
			}
			items = append(items, r.Text+" at "+clockPhrase(due))
		}
		return sraixResponse{text: joinWithAnd(items), set: map[string]string{"reminders_today": joinWithAnd(items)}}, nil

	case "briefing_status":
		for _, r := range store.List(user, true) {
			if r.Input == BriefingInput {
				return reply(fmt.Sprintf("Your daily briefing is %s; the next one is %s.", reminderWhen(r, now), eventWhen(calendarEvent{start: r.dueIn(now.Location())}, now, true)))
			}
		}
		return reply("You don't have a daily briefing. Say \"send me a daily briefing at 7am\" to get one.")

	case "delete":
		list := store.List(user, false)
		var match []Reminder
		if n, err := strconv.Atoi(strings.TrimPrefix(strings.ToLower(input), "number ")); err == nil {
			if n >= 1 && n <= len(list) {
				match = []Reminder{list[n-1]}
			}
		} else {
			want := strings.ToLower(cleanReminderTask(input))
			for _, r := range list {
				if strings.Contains(strings.ToLower(r.Text), want) {
					match = append(match, r)
				}
			}
		}
		switch len(match) {
		case 0:
			return reply("I couldn't find that reminder. Say \"show my reminders\" to see them.")
		case 1:
			if _, err := store.Delete(match[0].ID); err != nil {
				return sraixResponse{}, err
			}
			return reply(fmt.Sprintf("Deleted the reminder to %s.", match[0].Text))
		}
		return reply(fmt.Sprintf("%d reminders match that. Which number? Say \"show my reminders\" to see them.", len(match)))

	case "briefing":
		if chat == "" {
			return sraixResponse{}, fmt.Errorf("reminders need the chat to deliver to")
		}
		_, due, _, err := parseReminderText("briefing every day "+input, now)
		if err != nil {
			return reply("What time should I send your daily briefing? For example, \"send me a daily briefing at 7am\".")
		}
		for _, r := range store.List(user, true) {
			if r.Input == BriefingInput {
				if _, err := store.Delete(r.ID); err != nil {
					return sraixResponse{}, err
				}
			}
		}
		r := Reminder{User: user, Chat: chat, Input: BriefingInput, Text: "daily briefing", Due: due, Repeat: "daily", At: due.In(now.Location()).Format("15:04"), Created: now}
		if _, err := store.Add(r); err != nil {
			return sraixResponse{}, err
		}
		return reply(fmt.Sprintf("Okay, I'll send you a briefing every day at %s, starting %s.", clockPhrase(due), eventWhen(calendarEvent{start: due}, now, true)))

	case "briefing_off":
		stopped := false
		for _, r := range store.List(user, true) {
			if r.Input == BriefingInput {
				if _, err := store.Delete(r.ID); err != nil {
					return sraixResponse{}, err
				}
				stopped = true
			}
		}
		if !stopped {
			return reply("You don't have a daily briefing set up.")
		}
		return reply("Okay, I've stopped your daily briefing.")
	}
	return sraixResponse{}, fmt.Errorf("unknown reminders operation %q", config.Operation)
}
