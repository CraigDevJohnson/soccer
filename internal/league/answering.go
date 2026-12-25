package league

import (
	"context"
	"errors"
	"time"
)

const (
	// answeredFor is how long an answer from the league counts. It is longer
	// than the 15 minutes between scheduled checks (infra/schedule.tf), so an
	// instance the schedule keeps reaching never asks for a page.
	answeredFor = 20 * time.Minute
	// failedFor is how long a failure counts. It is short, so a page doesn't
	// report an outage that is over, and is the Directory's own wait between
	// tries (listRetryDelay).
	failedFor = listRetryDelay
)

// outcome is how the league did when it was last asked. The zero value means
// it has not been asked yet.
type outcome struct {
	at       time.Time
	answered bool
}

func (o outcome) current(now time.Time) bool {
	if o.at.IsZero() {
		return false
	}
	if o.answered {
		return now.Before(o.at.Add(answeredFor))
	}
	return now.Before(o.at.Add(failedFor))
}

// note keeps how one read of a Team or a Team list ended. "No such Team" is
// an answer. A canceled read says nothing about the league.
func (c *Client) note(err error) {
	answered := err == nil || errors.Is(err, ErrTeamNotFound)
	if !answered && !errors.Is(err, ErrUnavailable) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last = outcome{at: c.now(), answered: answered}
}

func (c *Client) lastOutcome() (outcome, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last, c.last.current(c.now())
}

// Answering reports whether the league's schedule service is answering, from
// what this instance last heard. Only when that is too old does it run one
// Check, which callers at the same moment share.
func (c *Client) Answering(ctx context.Context) (bool, error) {
	c.asking.Lock()
	defer c.asking.Unlock()
	if last, current := c.lastOutcome(); current {
		return last.answered, nil
	}
	err := c.Check(ctx)
	if last, current := c.lastOutcome(); current {
		return last.answered, nil
	}
	return false, err
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}
