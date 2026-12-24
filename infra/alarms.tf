# Three alarms, one per cause, on the account's alerts topic, which emails
# Craig: the league failed, the code failed, or Lambda failed.

# Keep the LeagueUnavailable metric name to preserve its history.
resource "aws_cloudwatch_log_metric_filter" "league_unavailable" {
  name           = "${local.name}-league-unavailable"
  log_group_name = aws_cloudwatch_log_group.server.name
  pattern        = "{ $.msg = \"league_unavailable\" }"

  metric_transformation {
    name          = "LeagueUnavailable"
    namespace     = "Soccer/Backend/${var.site_environment}"
    value         = "1"
    default_value = "0"
  }
}

# The metric only has data when someone asks, so one failed request holds the
# alarm for two hours: a calendar app that asks again each hour keeps it in
# ALARM through the outage. It notifies no OK, because it clears when the
# failed requests stop, which does not show that the league answers again.
resource "aws_cloudwatch_metric_alarm" "league_unavailable" {
  alarm_name          = "${local.name}-league-unavailable"
  alarm_description   = "The league's schedule service did not answer usefully (503). Nothing here needs fixing unless it lasts. The alarm clears two hours after the last failed request and sends no OK, so check the league before trusting it. See docs/operations/deploy.md."
  namespace           = aws_cloudwatch_log_metric_filter.league_unavailable.metric_transformation[0].namespace
  metric_name         = aws_cloudwatch_log_metric_filter.league_unavailable.metric_transformation[0].name
  statistic           = "Sum"
  period              = 300
  evaluation_periods  = 24
  datapoints_to_alarm = 1
  threshold           = 1
  comparison_operator = "GreaterThanOrEqualToThreshold"
  treat_missing_data  = "notBreaching"
  alarm_actions       = var.league_alarm_notifies ? [var.alert_topic_arn] : []
}

resource "aws_cloudwatch_log_metric_filter" "internal_error" {
  name           = "${local.name}-internal-error"
  log_group_name = aws_cloudwatch_log_group.server.name
  pattern        = "{ $.level = \"ERROR\" }"

  metric_transformation {
    name          = "InternalError"
    namespace     = "Soccer/Backend/${var.site_environment}"
    value         = "1"
    default_value = "0"
  }
}

resource "aws_cloudwatch_metric_alarm" "internal_error" {
  alarm_name          = "${local.name}-internal-error"
  alarm_description   = "The Let's Plan Soccer backend hit an internal error (500). The ERROR line in its log group says which. See docs/operations/deploy.md."
  namespace           = aws_cloudwatch_log_metric_filter.internal_error.metric_transformation[0].namespace
  metric_name         = aws_cloudwatch_log_metric_filter.internal_error.metric_transformation[0].name
  statistic           = "Sum"
  period              = 300
  evaluation_periods  = 1
  threshold           = 1
  comparison_operator = "GreaterThanOrEqualToThreshold"
  treat_missing_data  = "notBreaching"
  alarm_actions       = [var.alert_topic_arn]
  ok_actions          = [var.alert_topic_arn]
}

# A crash or a run that hit Lambda's timeout; the code answers every other
# failure itself, as a 5xx the site relays.
resource "aws_cloudwatch_metric_alarm" "failing" {
  alarm_name          = "${local.name}-failing"
  alarm_description   = "The Let's Plan Soccer backend crashed or timed out. See docs/operations/deploy.md."
  namespace           = "AWS/Lambda"
  metric_name         = "Errors"
  dimensions          = { FunctionName = aws_lambda_function.server.function_name }
  statistic           = "Sum"
  period              = 300
  evaluation_periods  = 1
  threshold           = 1
  comparison_operator = "GreaterThanOrEqualToThreshold"
  treat_missing_data  = "notBreaching"
  alarm_actions       = [var.alert_topic_arn]
  ok_actions          = [var.alert_topic_arn]
}
