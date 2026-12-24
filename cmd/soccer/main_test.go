package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/aws/aws-lambda-go/events"
)

// request is a Function URL event, trimmed to what the adapter reads.
const request = `{"version": "2.0", "rawPath": "/links", "rawQueryString": "a=1", "headers": {"content-type": "application/json"},
  "requestContext": {"domainName": "example.lambda-url.us-west-2.on.aws", "http": {"method": "POST", "path": "/links"}},
  "body": "{\"task\":\"league-check\"}", "isBase64Encoded": false}`

func TestLambdaTellsARequestFromTheScheduledCheck(t *testing.T) {
	var served, checks int
	passes := true
	handle := lambdaHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served++
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/links" || r.URL.RawQuery != "a=1" || string(body) != `{"task":"league-check"}` {
			t.Errorf("the router got %s %s with body %s", r.Method, r.URL, body)
		}
		w.WriteHeader(http.StatusCreated)
	}), func(context.Context) bool { checks++; return passes })

	out, err := handle(t.Context(), json.RawMessage(request))
	if res, ok := out.(events.APIGatewayV2HTTPResponse); err != nil || !ok || res.StatusCode != http.StatusCreated || served != 1 || checks != 0 {
		t.Fatalf("a request: %v, %v; %d served, %d checks", out, err, served, checks)
	}

	for _, passes = range []bool{true, false} {
		checks = 0
		if out, err := handle(t.Context(), json.RawMessage(`{"task":"league-check"}`)); out != nil || err != nil || checks != 1 || served != 1 {
			t.Fatalf("a check that passes = %v: %v, %v; %d served, %d checks", passes, out, err, served, checks)
		}
	}

	served, checks = 0, 0
	for _, raw := range []string{
		`{}`, `null`, `"league-check"`, `not json`, `{"task": "other"}`, `{"task": ["league-check"]}`,
		`{"source": "aws.events", "detail-type": "Scheduled Event", "detail": {}}`,
		`{"version": "2.0", "requestContext": {"http": {"method": ""}}}`,
	} {
		if out, err := handle(t.Context(), json.RawMessage(raw)); err == nil || out != nil {
			t.Errorf("%s: %v, %v; want an error", raw, out, err)
		}
	}
	if served != 0 || checks != 0 {
		t.Errorf("unknown events reached the router %d times and ran %d checks", served, checks)
	}
}

func TestCommandExitCodes(t *testing.T) {
	for _, tt := range []struct {
		name   string
		args   []string
		passes bool
		code   int
		checks int
	}{
		{"passed", []string{"league-check"}, true, 0, 1},
		{"failed", []string{"league-check"}, false, 1, 1},
		{"unknown", []string{"league-chek"}, true, 2, 0},
		{"extra", []string{"league-check", "now"}, true, 2, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checks := 0
			code := command(tt.args, func(context.Context) bool { checks++; return tt.passes })
			if code != tt.code || checks != tt.checks {
				t.Errorf("exit %d after %d checks, want %d after %d", code, checks, tt.code, tt.checks)
			}
		})
	}
}
