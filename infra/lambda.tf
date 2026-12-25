# The backend: one Go function behind a Function URL that only the site's
# role may call with signed requests (the-lobby ADR 0006).

locals {
  # The site may call only backends named *-<its environment>-* (the-lobby's
  # site boundary), so the name carries the site's environment.
  name           = "${var.resource_prefix}-${var.site_environment}-server"
  log_group_name = "/aws/lambda/${local.name}"

  # The same environment's Boise archive (infra/archive).
  archive_bucket = "soccer-archive-${var.site_environment}-${var.account_id}"

  # The settings the code reads (README); the optional ones are left out
  # rather than set empty, so the code's defaults apply.
  environment = { for key, value in {
    LINK_BASE_URL      = var.link_base_url
    LEAGUE_BASE_URL    = var.league_base_url
    LEAGUE_FACILITY_ID = var.league_facility_id
    LAST_KNOWN_BUCKET  = local.archive_bucket
  } : key => value if value != null }
}

resource "aws_cloudwatch_log_group" "server" {
  name              = local.log_group_name
  retention_in_days = var.log_retention_days
}

resource "aws_iam_role" "server" {
  name = local.name
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "LambdaAssumes"
      Effect    = "Allow"
      Action    = "sts:AssumeRole"
      Principal = { Service = "lambda.amazonaws.com" }
    }]
  })
  permissions_boundary = var.permissions_boundary_arn
}

# Least privilege (aws-design.md G7): the function writes its own log group,
# reads the one archive file the page may show while the league is down, and
# touches nothing else in AWS. The league is reached over the internet.
resource "aws_iam_role_policy" "server" {
  name = "logs"
  role = aws_iam_role.server.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid      = "OwnLogsOnly"
      Effect   = "Allow"
      Action   = ["logs:CreateLogStream", "logs:PutLogEvents"]
      Resource = ["${aws_cloudwatch_log_group.server.arn}:*"]
      }, {
      Sid      = "LastKnownGamesOnly"
      Effect   = "Allow"
      Action   = ["s3:GetObject"]
      Resource = ["arn:aws:s3:::${local.archive_bucket}/control/last-known-games.json"]
    }]
  })
}

resource "aws_lambda_function" "server" {
  function_name = local.name
  description   = "The Let's Plan Soccer backend for The Lobby (${var.site_environment})."
  role          = aws_iam_role.server.arn

  filename         = var.package_path
  source_code_hash = filebase64sha256(var.package_path)
  handler          = "bootstrap"
  runtime          = "provided.al2023"
  architectures    = ["arm64"]

  memory_size = 256
  # The Lobby's soccer client waits 7 seconds. The router sets a 6-second
  # request deadline. Lambda limits the whole invocation to 10 seconds.
  timeout = 10

  environment {
    variables = local.environment
  }

  logging_config {
    log_format = "Text"
    log_group  = aws_cloudwatch_log_group.server.name
  }

  depends_on = [aws_iam_role_policy.server]
}

resource "aws_lambda_function_url" "server" {
  function_name      = aws_lambda_function.server.function_name
  authorization_type = "AWS_IAM"
}

# The site's role is the only principal granted a call to the URL. The one
# other grant is EventBridge's, in schedule.tf. The second statement here is
# the lambda:InvokeFunction grant AWS also requires for a Function URL,
# limited to calls that come through the URL. AWS lets
# a principal in the same account call the URL on its own identity policy
# too, so the account's workload roles carrying no lambda:InvokeFunctionUrl
# (aws-design.md G7) is what keeps the site the only caller; the admin
# profile can call it, which docs/operations/deploy.md uses for its check.
resource "aws_lambda_permission" "site_url" {
  statement_id           = "AllowSiteThroughFunctionUrl"
  action                 = "lambda:InvokeFunctionUrl"
  function_name          = aws_lambda_function.server.function_name
  principal              = var.site_role_arn
  function_url_auth_type = "AWS_IAM"
}

resource "aws_lambda_permission" "site_invoke" {
  statement_id             = "AllowSiteInvokeThroughFunctionUrl"
  action                   = "lambda:InvokeFunction"
  function_name            = aws_lambda_function.server.function_name
  principal                = var.site_role_arn
  invoked_via_function_url = true
}
