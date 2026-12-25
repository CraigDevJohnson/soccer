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
// older of its own division's check and those of the divisions that listed
// them. GameLength is its own division's, and zero when the league gave none.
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

// recent says whether the division was checked within MaxAge. A missing time
// reads as year 1, which is too old. A time still to come says nothing about
// the age.
func (d division) recent(now time.Time) bool {
	age := now.Sub(d.CheckedAt)
	return age >= 0 && age <= MaxAge
}

func (d division) gameLength() time.Duration {
	return time.Duration(d.GameMinutes * float64(time.Minute))
}

// season is empty when the league gave none.
func season(d division) string {
	if d.Season <= 0 {
		return ""
	}
	return strconv.Itoa(d.Season)
}

// Team returns the Team's games that have not started by now, or ErrNone when
// there are none or its own division was last checked more than MaxAge ago. The
// league can list a Team's game in another division, and can name no division
// for a Team, so every recently checked division's games count. The file names
// each Team under its own division, also when that division lists none of its
// games. The file is read on every call: calls come only during an outage.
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
	own := slices.IndexFunc(f.Divisions, func(d division) bool {
		return slices.ContainsFunc(d.Teams, func(t listedTeam) bool { return t.ID == teamID })
	})
	if own >= 0 {
		d := f.Divisions[own]
		if !d.recent(now) {
			return Team{}, ErrNone
		}
		team.Division = league.Division{ID: d.ID, Name: d.Name, Code: d.Code}
		team.Season = season(d)
		team.GameLength = d.gameLength()
		team.CheckedAt = d.CheckedAt
	}
	seen := map[string]bool{}
	for _, d := range f.Divisions {
		if !d.recent(now) {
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
			// Its own division, or else the newest list, describes the Team.
			if len(team.Games) == 0 {
				team.Name = name
				if own < 0 {
					team.Season = season(d)
					team.GameLength = d.gameLength()
				}
			}
			if team.CheckedAt.IsZero() || d.CheckedAt.Before(team.CheckedAt) {
				team.CheckedAt = d.CheckedAt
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
