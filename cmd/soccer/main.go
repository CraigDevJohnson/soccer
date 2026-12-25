// The Let's Plan Soccer backend. On Lambda it serves through the Function
// URL adapter (payload format 2.0, the same shape API Gateway's HTTP API
// sends) and runs a league check when the schedule's event arrives. Anywhere
// else it listens on a local port, or runs one check as `soccer league-check`.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/awslabs/aws-lambda-go-api-proxy/httpadapter"

	"github.com/CraigDevJohnson/soccer/internal/api"
	"github.com/CraigDevJohnson/soccer/internal/lastknown"
	"github.com/CraigDevJohnson/soccer/internal/league"
	"github.com/CraigDevJohnson/soccer/internal/next"
)

// leagueCheck names the check in the schedule's event (infra/schedule.tf) and
// on the command line.
const leagueCheck = "league-check"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	client := league.NewClient(os.Getenv("LEAGUE_BASE_URL"))
	client.Log = log
	if id := os.Getenv("LEAGUE_FACILITY_ID"); id != "" {
		client.FacilityID = id
	}
	directory := league.NewSearchDirectory(client, log)
	divisions := league.NewDivisionCache(client)
	h := &api.Handler{
		Teams:       client,
		Directory:   directory,
		Divisions:   divisions,
		League:      client,
		Next:        &next.Resolver{Lists: directory, Divisions: divisions},
		LinkBaseURL: os.Getenv("LINK_BASE_URL"),
		Log:         log,
	}
	if bucket := os.Getenv("LAST_KNOWN_BUCKET"); bucket != "" {
		h.LastKnown = lastknown.FromS3(bucket)
	}
	handler := h.Router()
	check := func(ctx context.Context) bool { return league.RunCheck(ctx, client, log) }

	if os.Getenv("AWS_LAMBDA_RUNTIME_API") != "" {
		lambda.Start(lambdaHandler(handler, check))
		return
	}
	if len(os.Args) > 1 {
		os.Exit(command(os.Args[1:], check))
	}
	addr := os.Getenv("SOCCER_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8081"
	}
	srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	log.Info("listening", "addr", "http://"+addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Error("serve", "err", err)
		os.Exit(1)
	}
}

// lambdaHandler tells a Function URL request from the schedule's event. A
// failed check is a result the log line carries, so Lambda gets no error for
// it: an error would count as a crash and make Lambda run the event again.
func lambdaHandler(router http.Handler, check func(context.Context) bool) func(context.Context, json.RawMessage) (any, error) {
	proxy := httpadapter.NewV2(router)
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var request events.APIGatewayV2HTTPRequest
		if json.Unmarshal(raw, &request) == nil && request.RequestContext.HTTP.Method != "" {
			return proxy.ProxyWithContext(ctx, request)
		}
		var scheduled struct {
			Task string `json:"task"`
		}
		if json.Unmarshal(raw, &scheduled) == nil && scheduled.Task == leagueCheck {
			check(ctx)
			return nil, nil
		}
		return nil, errors.New("unrecognized event")
	}
}

// command runs what the command line asks for and returns the exit code.
func command(args []string, check func(context.Context) bool) int {
	if !slices.Equal(args, []string{leagueCheck}) {
		fmt.Fprintln(os.Stderr, "usage: soccer [league-check]")
		return 2
	}
	if !check(context.Background()) {
		return 1
	}
	return 0
}
