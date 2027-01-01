@postgres
Feature: Account usage
  An admin reads what the account used, from infraweave's own runs, workers and
  logins. A state's minutes last until the run's next transition and count on
  the UTC day the state began; the totals count only the states a worker
  executes. A run is private when it has a worker pool, and only private
  workers count as workers. usage covers the 30 days before today, without a
  price or a billing period; runMinutesUsage covers the window asked for. The
  same figures download as CSV at the path Spacelift's client reads.
  ref: report 19 § 11; decision 0021

  Background:
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through B for token "m"
    And midnight UTC 3 days ago is "day", and tomorrow's is "tomorrow"
    And midnight UTC 0 days ago is "today", and tomorrow's is "tomorrow"

  @op:usage @op:runMinutesUsage @case:success
  Scenario: A public and a private run count the minutes their workers executed
    Given 3 days ago the account "acme" had a PROPOSED run "plan" of the stack "infra" on a public worker that was "QUEUED 600, PLANNING 90"
    And 3 days ago the account "acme" had a TRACKED run "apply" of the stack "infra" on the pool "pool" that was "QUEUED 60, APPLYING 30"
    And 40 days ago the account "acme" had a TRACKED run "old" of the stack "infra" on a public worker that was "APPLYING 3600"
    And 2 days ago the account "acme" had 3 workers of the pool "pool" registered for 2 minutes
    And 2 days ago the account "acme" had 2 workers of the pool "other" registered for 1 minutes
    And 0 days ago the account "acme" had 9 workers of the pool "pool" registered for 1 minutes
    When token "h" sends "GET /api/v1/run-minutes-usage?input=%7B%22startTime%22%3A{day}%2C%22endTime%22%3A{tomorrow}%7D" through A
    Then the answer's window is '{"start":{day},"end":{today}}'
    And the answer's totals is '{"publicMinutes":1.5,"privateMinutes":0.5}'
    And the answer's dailyByRunType is '[{"day":{day},"runType":"PROPOSED","minutes":11.5},{"day":{day},"runType":"TRACKED","minutes":1.5}]'
    And the answer's dailyByRunState is '[{"day":{day},"runState":"APPLYING","minutes":0.5},{"day":{day},"runState":"PLANNING","minutes":1.5},{"day":{day},"runState":"QUEUED","minutes":11}]'
    When token "h" sends "GET /api/v1/usage" through B
    Then the answer's usedMinutes is '2'
    And the answer's usedPublicMinutes is '2'
    And the answer's usedPrivateMinutes is '1'
    And the answer's usedWorkers is '5'
    And the answer's usedSeats is '2'
    And the answer's allowedMinutes is 'null'
    And the answer's logins is '[]'
    And the answer's upcomingInvoiceTotalAmount is '0'
    And the answer leaves out "billingPeriodStart"
    And the answer leaves out "pricePerWorker"

  @op:runMinutesUsage @case:failure
  Scenario: A window that is not whole UTC days, or is longer than 62 of them, is refused
    When token "h" sends "GET /api/v1/run-minutes-usage?input=%7B%22startTime%22%3A{day}%2C%22endTime%22%3A1800000001%7D" through A
    Then it answers a 422 problem "validation-failed"
    And the answer's detail is '"startTime and endTime must be midnight UTC, i.e. whole multiples of 86400"'
    When token "h" sends "GET /api/v1/run-minutes-usage?input=%7B%22startTime%22%3A0%2C%22endTime%22%3A{day}%7D" through B
    Then it answers a 422 problem "validation-failed"
    And the answer's detail is '"the window may span at most 62 days"'
    And the problem refuses the field "#/query/input" as "rule"

  @op:usage @case:failure
  Scenario: Without a credential no usage is read
    Then "GET /api/v1/usage" with no credential through A answers a 401 problem "unauthenticated"
    And "GET /usageanalytics/csv" with no credential through B answers a 401 problem "unauthenticated"

  @op:billableUsage @op:billableLimit @case:failure
  Scenario: No product is billed by its use
    When token "h" sends "GET /api/v1/billable-usage?products=DEPLOY_MINUTES" through A
    Then it answers a 403 problem "installation-unsupported"
    And the answer's detail is '"billable usage is not enabled for this account"'
    When token "h" sends "GET /api/v1/billable-limit?products=DEPLOY_MINUTES" through B
    Then it answers a 403 problem "installation-unsupported"

  @op:usage @op:runMinutesUsage @op:billableUsage @op:billableLimit @case:denial
  Scenario: Only an admin of an account whose tier has usage reads it
    When token "m" sends "GET /api/v1/usage" through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "GET /api/v1/run-minutes-usage?input=%7B%22startTime%22%3A{day}%2C%22endTime%22%3A{today}%7D" through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "GET /api/v1/billable-usage?products=DEPLOY_MINUTES" through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "GET /api/v1/billable-limit?products=DEPLOY_MINUTES" through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "GET /usageanalytics/csv" through A
    Then it answers a 403 problem "forbidden"
    When token "op" creates the tier "Gold" with the feature "stacks" through A
    And token "op" gives the accountAdmin organization the tier "Gold" through A
    And token "op" turns billing on through A
    Then "GET /api/v1/usage" through B with token "h" eventually answers a 403 problem "feature-not-in-tier"
    And "GET /usageanalytics/csv" through B with token "h" answers a 403 problem "feature-not-in-tier"

  Scenario: The usage downloads as CSV without an empty row
    Given a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra, main","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    And the answer's id names "stack"
    And 3 days ago the account "acme" had a TRACKED run "apply" of the stack "stack" on the pool "pool" that was "QUEUED 0, PLANNING 90, APPLYING 30"
    And 3 days ago the account "acme" had 2 workers of the pool "pool" registered for 1 minutes
    And 2 days ago the account "acme" had 0 workers of the pool "pool" registered for 1 minutes
    When token "h" sends "GET /usageanalytics/csv" through A
    Then the answer is the CSV
      """
      id,count,timestamp_unix,worker_pool_name
      1,2,{day},Builders
      """
    When token "h" sends "GET /usageanalytics/csv?aspect=run-minutes&groupBy=run-state" through B
    Then the answer is the CSV
      """
      timestamp_unix,state_duration_minutes,public,run_state,run_type,run_ulid,stack_name,stack_slug,stack_ulid,is_stack,worker_pool_name,worker_pool_ulid
      {apply_2},1.5,false,PLANNING,TRACKED,{apply},"Infra, main",infra-main,{stack},true,Builders,{pool}
      {apply_3},0.5,false,APPLYING,TRACKED,{apply},"Infra, main",infra-main,{stack},true,Builders,{pool}
      """
    When token "h" sends "GET /usageanalytics/csv?aspect=run-minutes" through A
    Then the answer is the CSV
      """
      timestamp_unix,state_duration_minutes,public,run_state,run_type,run_ulid,stack_name,stack_slug,stack_ulid,is_stack,worker_pool_name,worker_pool_ulid
      {apply_2},2,false,,TRACKED,{apply},"Infra, main",infra-main,{stack},true,Builders,{pool}
      """

  Scenario: An export of an unknown aspect, grouping, date or window is refused
    When token "h" sends "GET /usageanalytics/csv?aspect=seats" through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "#/query/aspect" as "enum"
    When token "h" sends "GET /usageanalytics/csv?aspect=run-minutes&groupBy=day" through B
    Then it answers a 422 problem "validation-failed"
    When token "h" sends "GET /usageanalytics/csv?since=yesterday" through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "#/query/since" as "format"
    When token "h" sends "GET /usageanalytics/csv?since=2026-01-01&until=2026-12-01" through B
    Then it answers a 422 problem "validation-failed"
    And the answer's detail is '"the window may span at most 62 days"'
