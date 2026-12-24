# Three alarms, one per cause, on the account's alerts topic, which emails
# Craig: no league check passes, the code failed, or Lambda failed.

# The league_check line comes from the schedule in schedule.tf. The default
# of 0 makes a period with only a failed check a real zero. With no value
# there, CloudWatch would look back to older successes.
resource "aws_cloudwatch_log_metric_filter" "league_check_succeeded" {
  name           = "${local.name}-league-check-succeeded"
  log_group_name = aws_cloudwatch_log_group.server.name
  pattern        = "{ $.msg = \"league_check\" && $.result = \"ok\" }"

  metric_transformation {
    name          = "LeagueCheckSucceeded"
    namespace     = "Soccer/Backend/${var.site_environment}"
    value         = "1"
    default_value = "0"
  }
}

# OK must mean that a check succeeded recently. So the alarm watches
# successes and not failures, and missing data is breaching: a check that
# stops running turns the alarm red too.
#
# A period is 20 minutes, longer than the 15 between checks. CloudWatch
# evaluates every minute over a window that slides, so with 15-minute periods
# one failed check left the next success at the window's edge, and a data
# point that arrived late sent an ALARM and an OK a minute apart. Over 40
# minutes, one failed check never alarms and two in a row always do.
resource "aws_cloudwatch_metric_alarm" "league_unavailable" {
  alarm_name          = "${local.name}-league-unavailable"
  alarm_description   = "No check of the league's schedule service has succeeded for 40 minutes: the league is down, it answers in a shape the code cannot read, or the check is not running. OK means a check succeeded. See docs/operations/deploy.md."
  namespace           = aws_cloudwatch_log_metric_filter.league_check_succeeded.metric_transformation[0].namespace
  metric_name         = aws_cloudwatch_log_metric_filter.league_check_succeeded.metric_transformation[0].name
  statistic           = "Sum"
  period              = 1200
  evaluation_periods  = 2
  datapoints_to_alarm = 2
  threshold           = 1
  comparison_operator = "LessThanThreshold"
  treat_missing_data  = "breaching"
  alarm_actions       = var.league_alarm_notifies ? [var.alert_topic_arn] : []
  ok_actions          = var.league_alarm_notifies ? [var.alert_topic_arn] : []
}

# No alarm watches this metric. It counts the requests that failed because
# the league did, for a reader who may see metrics and not log lines. Keep
# its name to preserve its history.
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
