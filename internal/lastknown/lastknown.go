// Package lastknown reads the coming games the archive worker saw when it
// last checked the league, for the page to show while the league is down. They
// are dated and never whole, so nothing that fills a calendar may use them.
package lastknown

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/CraigDevJohnson/soccer/internal/league"
)

// MaxAge is how long after a division's last check its games may be shown
// (Craig, 2026-12-24, the-lobby#342).
const MaxAge = 7 * 24 * time.Hour

// ErrNone means there are no games recent enough to show for the Team. It
// says nothing about whether the Team exists.
var ErrNone = errors.New("no last known games for the team")

// Team is a Team with the games the league listed for it. CheckedAt is the
// oldest check among the divisions that listed them. GameLength is its own
// division's, and zero when the league gave none.
type Team struct {
	league.Team
	CheckedAt  time.Time
	GameLength time.Duration
}

// Games looks Teams up in the archive worker's file. Read fetches it.
type Games struct {
	Read func(ctx context.Context) ([]byte, error)
}

// file is what scripts/boise_collect/last_known.py writes.
type file struct {
	Version   int        `json:"version"`
	Divisions []division `json:"divisions"`
}

type division struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Code        string       `json:"code"`
	Season      int          `json:"season"`
	GameMinutes float64      `json:"game_minutes"` // the league's own number, which may have a fraction
	CheckedAt   time.Time    `json:"checked_at"`
	Teams       []listedTeam `json:"teams"`
	Games       []struct {
		ID     string `json:"id"`
		Start  string `json:"start"`
		Field  string `json:"field"`
		HomeID string `json:"home_id"`
		Home   string `json:"home"`
		AwayID string `json:"away_id"`
		Away   string `json:"away"`
	} `json:"games"`
}

type listedTeam struct {
	ID string `json:"id"`
}

// Team returns the Team's games that have not started by now, or ErrNone when
// there are none in a division checked within MaxAge. The league can list a
// Team's game in another division than the Team's own, and can name no division
// for a Team, so every division's games count. The file is read on every call:
// calls come only during an outage.
func (g *Games) Team(ctx context.Context, teamID string, now time.Time) (Team, error) {
	raw, err := g.Read(ctx)
	if err != nil {
		return Team{}, fmt.Errorf("reading the last known games: %w", err)
	}
	var f file
	if err := json.Unmarshal(raw, &f); err != nil {
		return Team{}, fmt.Errorf("decoding the last known games: %w", err)
	}
	if f.Version != 1 {
		return Team{}, fmt.Errorf("last known games: unknown version %d", f.Version)
	}
	// Newest check first, so that its copy of a game listed twice is the one
	// kept.
	slices.SortStableFunc(f.Divisions, func(a, b division) int { return b.CheckedAt.Compare(a.CheckedAt) })
	team := Team{Team: league.Team{ID: teamID}}
	listed := false
	seen := map[string]bool{}
	for _, d := range f.Divisions {
		length := time.Duration(d.GameMinutes * float64(time.Minute))
		if slices.ContainsFunc(d.Teams, func(t listedTeam) bool { return t.ID == teamID }) {
			listed = true
			team.Division = league.Division{ID: d.ID, Name: d.Name, Code: d.Code}
			team.GameLength = length
		}
		// A missing time reads as year 1, which is too old. A time still to
		// come says nothing about the age.
		if age := now.Sub(d.CheckedAt); age > MaxAge || age < 0 {
			continue
		}
		for _, game := range d.Games {
			name := ""
			switch teamID {
			case game.HomeID:
				name = game.Home
			case game.AwayID:
				name = game.Away
			default:
				continue
			}
			start, err := league.ParseLeagueTime(game.Start)
			if err != nil {
				return Team{}, fmt.Errorf("last known game %s: %w", game.ID, err)
			}
			if seen[game.ID] {
				continue
			}
			seen[game.ID] = true
			if start.Before(now) {
				continue
			}
			team.Name = name
			team.CheckedAt = d.CheckedAt
			if d.Season > 0 {
				team.Season = strconv.Itoa(d.Season)
			}
			if !listed {
				team.GameLength = length
			}
			team.Games = append(team.Games, league.Game{
				ID: game.ID, Start: start, Field: game.Field,
				Home: game.Home, Away: game.Away, HomeID: game.HomeID, AwayID: game.AwayID,
			})
		}
	}
	if len(team.Games) == 0 {
		return Team{}, ErrNone
	}
	return team, nil
}
