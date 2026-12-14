// Package calendar writes games as an iCalendar (.ics) file in Mountain time,
// carried over from soccer_scraper.
package calendar

import (
	"fmt"
	"strings"
	"time"

	ics "github.com/arran4/golang-ical"

	"github.com/CraigDevJohnson/soccer/internal/league"
)

const (
	// Location is the Facility's address, the same for every Boise game.
	Location = "Let's Play Soccer, Boise, 11448 W President Dr #8967, Boise, ID 83713, USA"
	// TimezoneName is the zone every event is written in; league.Mountain
	// is the same zone loaded.
	TimezoneName = "America/Denver"
	// AlarmTrigger reminds 40 minutes before a game, as soccer_scraper did.
	AlarmTrigger = "-PT40M"
	// RefreshInterval asks subscribing calendar apps to check back every few
	// hours; most ignore it and choose their own.
	RefreshInterval = "PT6H"
	uidDomain       = "soccer.craigdevjohnson.com"
)

// Event is one game to write. Home and Away are the two sides as the league
// lists them. TeamIsAway is true when only the away Team is selected.
type Event struct {
	GameID     string
	Start      time.Time
	End        time.Time
	Field      string
	Home       string
	Away       string
	TeamIsAway bool
	Result     league.Result
}

// Title puts the person's Team first and the field last. A final score
// replaces "vs" between the Teams.
func Title(e Event) string {
	title := matchup(e)
	if field := FieldLabel(e.Field); field != "" {
		title += " - " + field
	}
	return title
}

func (e Event) awayFirst() bool {
	if !e.TeamIsAway {
		return false
	}
	if e.Result.Score != nil {
		return true
	}
	away := strings.TrimSpace(e.Away)
	return away != "" && !strings.EqualFold(away, strings.TrimSpace(e.Home))
}

func matchup(e Event) string {
	first, second := e.Home, e.Away
	awayFirst := e.awayFirst()
	if awayFirst {
		first, second = second, first
	}
	if score := e.Result.Score; score != nil {
		firstGoals, secondGoals := score.Goals(awayFirst)
		return fmt.Sprintf("%s %d-%d %s", first, firstGoals, secondGoals, second)
	}
	return fmt.Sprintf("%s vs %s", first, second)
}

// FieldLabel names a field for a person: "Field 3" for a field the league
// numbers, a field it names as it is, "" for none.
func FieldLabel(field string) string {
	if n, ok := league.FieldNumber(field); ok {
		return "Field " + n
	}
	return strings.TrimSpace(field)
}

// Notice is an all-day note on one day, with no reminder and shown as
// free: the end of a Team's Session, written into its Session link. Day's
// date is used as it reads in Day's own location.
type Notice struct {
	TeamID      string
	Day         time.Time
	Summary     string
	Description string
	URL         string
}

// Calendar is a named list of events, and notices written after them.
type Calendar struct {
	Name    string
	Events  []Event
	Notices []Notice
}

// Write renders c as an iCalendar document. stamp is the DTSTAMP for every
// event. Each event's UID is built from its game ID alone, and each notice's
// from its Team ID, so a calendar app that fetches a Session link again
// updates them instead of duplicating them.
func Write(c Calendar, stamp time.Time) (string, error) {
	loc := league.Mountain
	cal := ics.NewCalendarFor("craigdevjohnson.com Let's Plan Soccer")
	cal.SetMethod(ics.MethodPublish)
	cal.SetCalscale("GREGORIAN")
	if c.Name != "" {
		cal.SetXWRCalName(c.Name)
	}
	cal.SetXWRTimezone(TimezoneName)
	cal.SetRefreshInterval(RefreshInterval) // the property already carries VALUE=DURATION
	cal.SetXPublishedTTL(RefreshInterval)
	addTimezone(cal)

	for _, e := range c.Events {
		ev := cal.AddEvent(fmt.Sprintf("game-%s@%s", e.GameID, uidDomain))
		ev.SetSummary(Title(e))
		ev.AddProperty(ics.ComponentPropertyDtStart, e.Start.In(loc).Format("20060102T150405"), ics.WithTZID(TimezoneName))
		ev.AddProperty(ics.ComponentPropertyDtEnd, e.End.In(loc).Format("20060102T150405"), ics.WithTZID(TimezoneName))
		ev.SetLocation(Location)
		ev.SetDescription(description(e))
		ev.SetDtStampTime(stamp.UTC())

		alarm := ev.AddAlarm()
		alarm.SetAction(ics.ActionDisplay)
		alarm.SetTrigger(AlarmTrigger)
		alarm.AddProperty(ics.ComponentPropertyDescription, "Soccer game starting soon")
	}
	for _, n := range c.Notices {
		ev := cal.AddEvent(fmt.Sprintf("session-over-%s@%s", n.TeamID, uidDomain))
		ev.SetSummary(n.Summary)
		ev.SetAllDayStartAt(n.Day)
		ev.SetAllDayEndAt(n.Day.AddDate(0, 0, 1))
		ev.SetTimeTransparency(ics.TransparencyTransparent)
		ev.SetDescription(n.Description)
		ev.SetURL(n.URL)
		ev.SetDtStampTime(stamp.UTC())
	}
	// iCalendar content lines end in CRLF (RFC 5545 §3.1).
	return cal.Serialize(ics.WithNewLineWindows), nil
}

// The site compares the first line to detect a change of field.
func description(e Event) string {
	lines := []string{}
	if field := FieldLabel(e.Field); field != "" {
		lines = append(lines, field)
	}
	lines = append(lines, fmt.Sprintf("%s vs %s", e.Home, e.Away), "Let's Play Soccer, Boise")
	if score := e.Result.Score; score != nil {
		lines = append(lines, fmt.Sprintf("Final: %s %d, %s %d", e.Home, score.Home, e.Away, score.Away))
	} else if text := e.Result.Text; text != "" {
		// The iCalendar writer escapes LF but leaves bare CR intact.
		text = strings.ReplaceAll(text, "\r\n", "\n")
		lines = append(lines, "Result: "+strings.ReplaceAll(text, "\r", "\n"))
	}
	return strings.Join(lines, "\n")
}

// addTimezone writes America/Denver's rules so calendar apps read each local
// time correctly: MST (UTC-7) from the first Sunday of November, MDT (UTC-6)
// from the second Sunday of March.
func addTimezone(cal *ics.Calendar) {
	tz := cal.AddTimezone(TimezoneName)

	standard := tz.AddStandard()
	standard.AddProperty(ics.ComponentProperty(ics.PropertyDtstart), "19701101T020000")
	standard.AddProperty(ics.ComponentProperty(ics.PropertyTzoffsetfrom), "-0600")
	standard.AddProperty(ics.ComponentProperty(ics.PropertyTzoffsetto), "-0700")
	standard.AddProperty(ics.ComponentProperty(ics.PropertyRrule), "FREQ=YEARLY;BYMONTH=11;BYDAY=1SU")
	standard.AddProperty(ics.ComponentProperty(ics.PropertyTzname), "MST")

	daylight := &ics.Daylight{}
	daylight.AddProperty(ics.ComponentProperty(ics.PropertyDtstart), "19700308T020000")
	daylight.AddProperty(ics.ComponentProperty(ics.PropertyTzoffsetfrom), "-0700")
	daylight.AddProperty(ics.ComponentProperty(ics.PropertyTzoffsetto), "-0600")
	daylight.AddProperty(ics.ComponentProperty(ics.PropertyRrule), "FREQ=YEARLY;BYMONTH=3;BYDAY=2SU")
	daylight.AddProperty(ics.ComponentProperty(ics.PropertyTzname), "MDT")
	tz.Components = append(tz.Components, daylight)
}

// Name joins Team names into a calendar name, such as "Rovers + Kickers".
func Name(teamNames []string) string {
	return strings.Join(teamNames, " + ")
}

// Filename suggests a download name built from the Team names.
func Filename(teamNames []string) string {
	var b strings.Builder
	for _, r := range strings.Join(teamNames, "_") {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteRune('_')
		}
	}
	name := b.String()
	if name == "" {
		name = "soccer"
	}
	if len(name) > 80 {
		name = name[:80]
	}
	return name + ".ics"
}
