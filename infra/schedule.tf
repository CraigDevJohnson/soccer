# Every deployment checks the league on the same schedule, so its alarm
# (alarms.tf) knows the league's state when no one asks.
resource "aws_cloudwatch_event_rule" "league_check" {
  name                = "${local.name}-league-check"
  description         = "Checks every 15 minutes that the league's schedule service answers."
  schedule_expression = "cron(0/15 * * * ? *)"
}

# The constant input is how the function tells this event from an HTTP
# request (cmd/soccer).
resource "aws_cloudwatch_event_target" "league_check" {
  rule      = aws_cloudwatch_event_rule.league_check.name
  target_id = "league-check"
  arn       = aws_lambda_function.server.arn
  input     = jsonencode({ task = "league-check" })
}

# A rule needs no role to start a function, only this permission. The
# source_arn keeps out every other rule, in this account or another.
resource "aws_lambda_permission" "league_check" {
  statement_id  = "AllowLeagueCheckSchedule"
  action        = "lambda:InvokeFunction"
  function_name = aws_lambda_function.server.function_name
  principal     = "events.amazonaws.com"
  source_arn    = aws_cloudwatch_event_rule.league_check.arn
}
