package league

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

const (
	// checkPrefix is the only search a check sends. It is fixed, as TeamList
	// requires, and one letter lists a few Teams where "%" lists them all.
	checkPrefix = "B"
	// checkBudget covers both requests of a scheduled check. No one waits for
	// it, so it can be longer than the router's request deadline. It leaves
	// room inside Lambda's 10 seconds.
	checkBudget = 8 * time.Second
)

// Check asks the league for what a calendar needs, a list of Teams and one
// Team with its games, and returns an error unless this code can read both.
// With no Team under checkPrefix, the list alone passes.
func (c *Client) Check(ctx context.Context) error {
	rows, err := c.searchTeams(ctx, checkPrefix)
	if err != nil {
		c.note(err)
		return err
	}
	teams, unreadable := c.keep(rows)
	if len(teams) == 0 {
		if unreadable > 0 {
			err := fmt.Errorf("%w: team list %q: no row has an ID and a name", ErrUnavailable, checkPrefix)
			c.note(err)
			return err
		}
		c.note(nil)
		return nil
	}
	_, err = c.Team(ctx, teams[0].ID)
	return err
}

// RunCheck runs one Check, writes its result as one league_check line and
// reports whether it passed. The league alarm counts the lines whose result
// is ok. A failure is a warning, never an ERROR or league_unavailable line,
// because those count as an internal error and as a failed request.
func RunCheck(ctx context.Context, c *Client, log *slog.Logger) bool {
	ctx, cancel := context.WithTimeout(ctx, checkBudget)
	defer cancel()
	start := time.Now()
	err := c.Check(ctx)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		log.Warn("league_check", "result", "failed", "err", err, "ms", ms)
		return false
	}
	log.Info("league_check", "result", "ok", "ms", ms)
	return true
}
