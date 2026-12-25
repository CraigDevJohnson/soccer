# Offline checks on the root. The provider is mocked, so no account is
# touched and no credentials are needed: `task infra:check`.

# The provider validates some computed values at plan time (ARNs), so those
# get realistic shapes here.
mock_provider "aws" {
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::111122223333:role/soccer-dev-server" }
  }
  mock_resource "aws_cloudwatch_log_group" {
    defaults = { arn = "arn:aws:logs:us-west-2:111122223333:log-group:/aws/lambda/soccer-dev-server" }
  }
  mock_resource "aws_lambda_function" {
    defaults = { arn = "arn:aws:lambda:us-west-2:111122223333:function:soccer-dev-server" }
  }
  mock_resource "aws_cloudwatch_event_rule" {
    defaults = { arn = "arn:aws:events:us-west-2:111122223333:rule/soccer-dev-server-league-check" }
  }
  mock_resource "aws_lambda_function_url" {
    defaults = { function_url = "https://mock.lambda-url.us-west-2.on.aws/" }
  }
}

variables {
  account_id       = "111122223333"
  site_environment = "dev"
  site_role_arn    = "arn:aws:iam::111122223333:role/site-dev-server"
  package_path     = "tests/fixtures/soccer.placeholder"
  link_base_url    = "https://site.example.com/soccer/link/"
  alert_topic_arn  = "arn:aws:sns:us-west-2:111122223333:alerts"
}

run "names_carry_the_site_environment" {
  command = plan

  assert {
    condition     = aws_lambda_function.server.function_name == "soccer-dev-server"
    error_message = "The function must be named <resource_prefix>-<site_environment>-server, so the site's boundary (*-dev-*) lets the site call it."
  }
  assert {
    condition     = aws_iam_role.server.name == "soccer-dev-server" && aws_cloudwatch_log_group.server.name == "/aws/lambda/soccer-dev-server"
    error_message = "The role and the log group take the function's name."
  }
  assert {
    condition     = aws_lambda_function.server.runtime == "provided.al2023" && aws_lambda_function.server.architectures == tolist(["arm64"]) && aws_lambda_function.server.handler == "bootstrap"
    error_message = "The zip from `task lambda` is one static arm64 binary named bootstrap for provided.al2023."
  }
  assert {
    condition     = aws_cloudwatch_log_group.server.retention_in_days == 30
    error_message = "Logs are kept 30 days by default (aws-design.md G8)."
  }
}

run "only_the_site_role_may_call_the_address" {
  command = plan

  assert {
    condition     = aws_lambda_function_url.server.authorization_type == "AWS_IAM"
    error_message = "The Function URL must require a signed request."
  }
  assert {
    condition     = aws_lambda_permission.site_url.principal == var.site_role_arn && aws_lambda_permission.site_url.action == "lambda:InvokeFunctionUrl" && aws_lambda_permission.site_url.function_url_auth_type == "AWS_IAM"
    error_message = "lambda:InvokeFunctionUrl goes to the site's role alone."
  }
  assert {
    condition     = aws_lambda_permission.site_invoke.principal == var.site_role_arn && aws_lambda_permission.site_invoke.action == "lambda:InvokeFunction" && aws_lambda_permission.site_invoke.invoked_via_function_url == true
    error_message = "lambda:InvokeFunction goes to the site's role alone, and only through the URL."
  }
}

run "the_league_check_runs_on_a_schedule" {
  command = plan

  assert {
    condition     = aws_cloudwatch_event_rule.league_check.name == "soccer-dev-server-league-check" && aws_cloudwatch_event_rule.league_check.schedule_expression == "cron(0/15 * * * ? *)"
    error_message = "The rule runs every 15 minutes, under a name the deploy role may manage (soccer-<env>-*)."
  }
  assert {
    condition     = aws_cloudwatch_event_target.league_check.rule == "soccer-dev-server-league-check" && aws_cloudwatch_event_target.league_check.arn == "arn:aws:lambda:us-west-2:111122223333:function:soccer-dev-server" && aws_cloudwatch_event_target.league_check.input == "{\"task\":\"league-check\"}"
    error_message = "The rule sends the function the exact event the code runs a league check on (cmd/soccer)."
  }
  assert {
    condition     = aws_cloudwatch_event_rule.league_check.event_pattern == null && length(aws_cloudwatch_event_target.league_check.dead_letter_config) == 0
    error_message = "Only the schedule starts the rule, and its target has no dead-letter queue. IAM restricts neither, so this test does (docs/operations/deploy.md)."
  }
  assert {
    condition = (
      aws_lambda_permission.league_check.function_name == "soccer-dev-server" &&
      aws_lambda_permission.league_check.action == "lambda:InvokeFunction" &&
      aws_lambda_permission.league_check.principal == "events.amazonaws.com" &&
      aws_lambda_permission.league_check.source_arn == "arn:aws:events:us-west-2:111122223333:rule/soccer-dev-server-league-check"
    )
    error_message = "EventBridge may start the function for this one rule. With no source_arn, a rule in any account could."
  }
}

run "the_role_may_only_write_its_own_logs_and_read_the_last_known_games" {
  command = plan

  assert {
    condition = (
      length(jsondecode(aws_iam_role_policy.server.policy).Statement) == 2 &&
      toset(jsondecode(aws_iam_role_policy.server.policy).Statement[0].Action) == toset(["logs:CreateLogStream", "logs:PutLogEvents"]) &&
      jsondecode(aws_iam_role_policy.server.policy).Statement[0].Resource == ["arn:aws:logs:us-west-2:111122223333:log-group:/aws/lambda/soccer-dev-server:*"] &&
      jsondecode(aws_iam_role_policy.server.policy).Statement[1].Action == ["s3:GetObject"] &&
      jsondecode(aws_iam_role_policy.server.policy).Statement[1].Resource == ["arn:aws:s3:::soccer-archive-dev-111122223333/control/last-known-games.json"]
    )
    error_message = "The function's policy must allow exactly its own log streams, that one archive file and nothing else (aws-design.md G7)."
  }
  assert {
    condition     = jsondecode(aws_iam_role.server.assume_role_policy).Statement[0].Principal.Service == "lambda.amazonaws.com"
    error_message = "Only Lambda may assume the role."
  }
  assert {
    condition     = aws_iam_role.server.permissions_boundary == null
    error_message = "No boundary unless one is given."
  }
}

run "the_code_gets_its_settings" {
  command = plan

  assert {
    condition     = aws_lambda_function.server.environment[0].variables == tomap({ LINK_BASE_URL = "https://site.example.com/soccer/link/", LAST_KNOWN_BUCKET = "soccer-archive-dev-111122223333" })
    error_message = "LINK_BASE_URL is set, and the league settings are left to the code's defaults when unset."
  }
  assert {
    condition     = aws_lambda_function.server.timeout == 10 && aws_lambda_function.server.memory_size == 256
    error_message = "A request answers within the router's 8-second deadline; 10 seconds covers it like the site's own function."
  }
}

run "league_settings_are_passed_when_set" {
  command = plan

  variables {
    league_base_url    = "https://league.example.com"
    league_facility_id = "7"
  }

  assert {
    condition = aws_lambda_function.server.environment[0].variables == tomap({
      LAST_KNOWN_BUCKET  = "soccer-archive-dev-111122223333"
      LINK_BASE_URL      = "https://site.example.com/soccer/link/"
      LEAGUE_BASE_URL    = "https://league.example.com"
      LEAGUE_FACILITY_ID = "7"
    })
    error_message = "The league settings reach the code when given."
  }
}

run "each_cause_has_its_own_alarm" {
  command = plan

  assert {
    condition = (
      aws_cloudwatch_log_metric_filter.league_unavailable.pattern == "{ $.msg = \"league_unavailable\" }" &&
      aws_cloudwatch_log_metric_filter.league_unavailable.metric_transformation[0].name == "LeagueUnavailable" &&
      aws_cloudwatch_log_metric_filter.league_unavailable.log_group_name == "/aws/lambda/soccer-dev-server"
    )
    error_message = "The LeagueUnavailable metric counts league_unavailable messages alone, under the name that holds its history."
  }
  assert {
    condition = (
      aws_cloudwatch_log_metric_filter.internal_error.pattern == "{ $.level = \"ERROR\" }" &&
      aws_cloudwatch_log_metric_filter.internal_error.metric_transformation[0].name == "InternalError" &&
      aws_cloudwatch_log_metric_filter.internal_error.log_group_name == "/aws/lambda/soccer-dev-server"
    )
    error_message = "The internal error filter counts the backend's ERROR lines alone."
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.internal_error.alarm_name == "soccer-dev-server-internal-error" && aws_cloudwatch_metric_alarm.internal_error.namespace == "Soccer/Backend/dev" && aws_cloudwatch_metric_alarm.internal_error.metric_name == "InternalError"
    error_message = "The internal error alarm watches the internal error filter's metric."
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.internal_error.evaluation_periods == 1 && aws_cloudwatch_metric_alarm.internal_error.alarm_actions == toset([var.alert_topic_arn]) && aws_cloudwatch_metric_alarm.internal_error.ok_actions == toset([var.alert_topic_arn])
    error_message = "One internal error in five minutes notifies the account's alerts topic, and clears there too."
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.failing.namespace == "AWS/Lambda" && aws_cloudwatch_metric_alarm.failing.metric_name == "Errors" && aws_cloudwatch_metric_alarm.failing.dimensions["FunctionName"] == "soccer-dev-server" && aws_cloudwatch_metric_alarm.failing.alarm_actions == toset([var.alert_topic_arn])
    error_message = "The failing alarm watches this function's Lambda errors and notifies the alerts topic."
  }
}

run "the_league_alarm_is_green_only_after_a_recent_success" {
  command = plan

  assert {
    condition = (
      aws_cloudwatch_log_metric_filter.league_check_succeeded.pattern == "{ $.msg = \"league_check\" && $.result = \"ok\" }" &&
      aws_cloudwatch_log_metric_filter.league_check_succeeded.log_group_name == "/aws/lambda/soccer-dev-server" &&
      aws_cloudwatch_log_metric_filter.league_check_succeeded.metric_transformation[0].value == "1"
    )
    error_message = "The metric counts the checks that succeeded, and no others."
  }
  assert {
    condition     = aws_cloudwatch_log_metric_filter.league_check_succeeded.metric_transformation[0].default_value == "0"
    error_message = "A period that held only a failed check must be a real zero, so CloudWatch does not reach back to older successes."
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.league_unavailable.alarm_name == "soccer-dev-server-league-unavailable" && aws_cloudwatch_metric_alarm.league_unavailable.namespace == "Soccer/Backend/dev" && aws_cloudwatch_metric_alarm.league_unavailable.metric_name == "LeagueCheckSucceeded"
    error_message = "The league alarm keeps its name and watches the successful checks, one namespace per site environment."
  }
  assert {
    condition = (
      aws_cloudwatch_metric_alarm.league_unavailable.statistic == "Sum" &&
      aws_cloudwatch_metric_alarm.league_unavailable.comparison_operator == "LessThanThreshold" &&
      aws_cloudwatch_metric_alarm.league_unavailable.threshold == 1 &&
      aws_cloudwatch_metric_alarm.league_unavailable.period == 1200 &&
      aws_cloudwatch_metric_alarm.league_unavailable.evaluation_periods == 2 &&
      aws_cloudwatch_metric_alarm.league_unavailable.datapoints_to_alarm == 2
    )
    error_message = "The league alarm goes red after two 20-minute periods in a row with no successful check, and one success turns it green. A period must be longer than the 15 minutes between checks, or one failed check can alarm."
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.league_unavailable.treat_missing_data == "breaching"
    error_message = "A check that stops running must turn the league alarm red."
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.league_unavailable.alarm_actions == toset([var.alert_topic_arn]) && aws_cloudwatch_metric_alarm.league_unavailable.ok_actions == toset([var.alert_topic_arn])
    error_message = "The league alarm notifies the alerts topic when the league goes down and when it is back, unless a deployment turns that off."
  }
}

run "a_deployment_can_leave_the_league_alarm_silent" {
  command = plan

  variables {
    league_alarm_notifies = false
  }

  assert {
    condition     = try(length(aws_cloudwatch_metric_alarm.league_unavailable.alarm_actions), 0) == 0 && try(length(aws_cloudwatch_metric_alarm.league_unavailable.ok_actions), 0) == 0
    error_message = "With league_alarm_notifies off, the league alarm notifies nothing."
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.internal_error.alarm_actions == toset([var.alert_topic_arn]) && aws_cloudwatch_metric_alarm.failing.alarm_actions == toset([var.alert_topic_arn])
    error_message = "Turning the league alarm's notice off leaves the code's own alarms notifying."
  }
}

run "link_base_url_must_be_the_site_link_path" {
  command = plan

  variables {
    link_base_url = "https://site.example.com/"
  }

  expect_failures = [var.link_base_url]
}

run "the_site_role_must_be_in_the_same_account" {
  command = plan

  variables {
    site_role_arn = "arn:aws:iam::444455556666:role/site-dev-server"
  }

  expect_failures = [var.site_role_arn]
}

run "the_alerts_topic_must_be_in_the_same_account_and_region" {
  command = plan

  variables {
    alert_topic_arn = "arn:aws:sns:us-east-1:111122223333:alerts"
  }

  expect_failures = [var.alert_topic_arn]
}

run "extra_tags_may_not_replace_the_fixed_ones" {
  command = plan

  variables {
    tags = { project = "something-else" }
  }

  expect_failures = [var.tags]
}

run "the_role_carries_the_boundary_it_is_given" {
  command = plan

  variables {
    permissions_boundary_arn = "arn:aws:iam::111122223333:policy/soccer-server-boundary-dev"
  }

  assert {
    condition     = aws_iam_role.server.permissions_boundary == "arn:aws:iam::111122223333:policy/soccer-server-boundary-dev"
    error_message = "The function's role carries the boundary infra/bootstrap made, which the deploy role requires."
  }
}

run "the_boundary_must_be_in_the_same_account" {
  command = plan

  variables {
    permissions_boundary_arn = "arn:aws:iam::444455556666:policy/soccer-server-boundary-dev"
  }

  expect_failures = [var.permissions_boundary_arn]
}

run "the_site_is_reported_for_the_smoke_test" {
  command = plan

  assert {
    condition     = output.link_base_url == "https://site.example.com/soccer/link/"
    error_message = "task infra:smoke reads where the site serves Session links from the link_base_url output."
  }
}
