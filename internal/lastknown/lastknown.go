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

// Team is a Team with the games its division listed at CheckedAt. GameLength
// is zero when the league gave none.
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
	Version   int `json:"version"`
	Divisions []struct {
		ID          string    `json:"id"`
		Name        string    `json:"name"`
		Code        string    `json:"code"`
		Season      int       `json:"season"`
		GameMinutes int       `json:"game_minutes"`
		CheckedAt   time.Time `json:"checked_at"`
		Teams       []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"teams"`
		Games []struct {
			ID     string `json:"id"`
			Start  string `json:"start"`
			Field  string `json:"field"`
			HomeID string `json:"home_id"`
			Home   string `json:"home"`
			AwayID string `json:"away_id"`
			Away   string `json:"away"`
		} `json:"games"`
	} `json:"divisions"`
}

// Team returns the Team's games that have not started by now, or ErrNone when
// there are none or its division was last checked more than MaxAge ago. The
// file is read on every call: calls come only during an outage.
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
	for _, d := range f.Divisions {
		for _, t := range d.Teams {
			if t.ID != teamID {
				continue
			}
			// A missing time reads as year 1, which is too old. A time still
			// to come says nothing about the age.
			if age := now.Sub(d.CheckedAt); age > MaxAge || age < 0 {
				return Team{}, ErrNone
			}
			season := ""
			if d.Season > 0 {
				season = strconv.Itoa(d.Season)
			}
			team := Team{
				Team: league.Team{
					ID: t.ID, Name: t.Name, Season: season,
					Division: league.Division{ID: d.ID, Name: d.Name, Code: d.Code},
				},
				CheckedAt:  d.CheckedAt,
				GameLength: time.Duration(d.GameMinutes) * time.Minute,
			}
			for _, game := range d.Games {
				if !slices.Contains([]string{game.HomeID, game.AwayID}, teamID) {
					continue
				}
				start, err := league.ParseLeagueTime(game.Start)
				if err != nil {
					return Team{}, fmt.Errorf("last known game %s: %w", game.ID, err)
				}
				if start.Before(now) {
					continue
				}
				team.Games = append(team.Games, league.Game{
					ID: game.ID, Start: start, Field: game.Field,
					Home: game.Home, Away: game.Away, HomeID: game.HomeID, AwayID: game.AwayID,
				})
			}
			if len(team.Games) == 0 {
				return Team{}, ErrNone
			}
			return team, nil
		}
	}
	return Team{}, ErrNone
}
