@postgres
Feature: Slack
  An admin connects an account to a Slack workspace, with the Slack app of
  the account or the installation's. What Slack sends counts only when the
  app in the address signed it within the last five minutes.
  ref: decision 0015 § "Slack, Teams and pull requests"

  Rule: An account connects with its own app or the installation's

    @op:slackOauthRedirect @op:slackAppConfig @op:slackIntegration @op:isGovSlackAvailable @case:failure
    Scenario: Without any app, connecting says so
      Given Slack and two infraweave servers, A and B, with no app of the installation's
      And the accountAdmin key is exchanged through A for token "h"
      When token "h" sends "GET /api/v1/slack-app-config" through A
      Then it answers 200
      And the answer's clientId is 'null'
      And the answer's canUpdate is 'true'
      And the answer's canDelete is 'false'
      When token "h" sends "POST /api/v1/slack-integration/oauth/redirect" through B
      Then it answers a 409 problem "invalid-state"
      And the problem's detail names "Neither the account nor the installation has a Slack app"
      When token "h" sends "GET /api/v1/slack-integration" through B
      Then it answers a 404 problem "not-found"

    @op:slackAppConfig @op:slackAppConfigSet @op:slackAppConfigDelete @op:slackAppManifest @op:slackOauthRedirect @op:slackIntegration @op:isGovSlackAvailable @op:integrationsCount @case:success
    Scenario: Two accounts connect one workspace, one with an app of its own
      Given Slack and two infraweave servers, A and B, with an app of the installation's
      And the accountAdmin key is exchanged through A for token "h"
      And the otherAccount key is exchanged through A for token "o"
      When token "h" sends "GET /api/v1/slack-app-config" through A
      Then it answers 200
      And the answer's clientId is '"installation-client"'
      And the answer's canUpdate is 'false'
      When token "h" sends "GET /api/v1/is-gov-slack-available" through B
      Then it answers 200
      Given token "h" connects the Slack workspace "T0ONE" with the app "installation" through A
      And the page says "Team T0ONE"
      When token "h" sends "GET /api/v1/slack-integration" through B
      Then it answers 200
      And the answer's teamID is '"T0ONE"'
      And the answer's teamName is '"Team T0ONE"'
      And the answer's slackEnvironment is '"COMMERCIAL"'
      When token "h" sends "GET /api/v1/integrations-count" through B
      Then the answer's slack is '1'
      Given token "o" goes to Slack to accept the app "installation" through A
      When token "o" comes back from Slack with what "o" was sent with and the workspace "T0ONE" through B
      Then it answers 409
      And the page says "needs an app of its own"
      Given token "o" makes a Slack app from its manifest through A, whose address is kept as "own"
      And token "o" enters the Slack app "second" through B
      And token "o" connects the Slack workspace "T0ONE" with the app "second" through A
      And token "o" makes a Slack app from its manifest through B, whose address is kept as "again"
      When Slack tells the address "{own}" that "T0ONE" app_uninstalled, signed by the app "second" now, through A, and is answered 200
      Then token "o" sends "GET /api/v1/slack-integration" through B
      And it answers a 404 problem "not-found"
      And token "h" sends "GET /api/v1/slack-integration" through B
      And it answers 200
      When token "o" sends "DELETE /api/v1/slack-app-config" through A
      Then it answers 200
      And the answer's clientId is '"installation-client"'
      And no answer of the scenario, log line of A or B, audit entry or event holds "second-client-secret"
      And no answer of the scenario, log line of A or B, audit entry or event holds "second-signing-secret"
      And no answer of the scenario, log line of A or B, audit entry or event holds "installation-client-secret"
      And no answer of the scenario, log line of A or B, audit entry or event holds "installation-signing-secret"
      And no answer of the scenario, log line of A or B, audit entry or event holds "bot-token-of"

  Rule: Only the member who started, and only the app itself, changes a connection

    Background:
      Given Slack and two infraweave servers, A and B, with an app of the installation's
      And the accountAdmin key is exchanged through A for token "h"
      And the otherAccount key is exchanged through A for token "o"
      And the noRole key is exchanged through A for token "m"

    @op:slackOauthRedirect @op:slackAppConfigSet @case:failure
    Scenario: What Slack sends back counts once and for the one it was sent with
      Given token "h" goes to Slack to accept the app "installation" through A
      When token "o" comes back from Slack with what "h" was sent with and the workspace "T0ONE" through B
      Then it answers 400
      And the page says "started by someone else"
      When token "m" comes back from Slack with what "h" was sent with and the workspace "T0ONE" through B
      Then it answers a 403 problem "forbidden"
      When token "h" comes back from Slack with what "h" was sent with and the workspace "T0ONE" through B
      Then it answers 200
      When token "h" comes back from Slack with what "h" was sent with and the workspace "T0TWO" through A
      Then it answers 400
      When token "h" sends "GET /api/v1/slack-integration" through A
      Then the answer's teamID is '"T0ONE"'
      When token "h" sends "POST /api/v1/slack-app-config/set" with '{"clientId":"","clientSecret":"","signingSecret":""}' through A
      Then it answers a 422 problem "validation-failed"

    @op:slackAppConfig @op:slackAppConfigSet @op:slackAppConfigDelete @op:slackAppManifest @op:slackIntegration @op:slackOauthRedirect @op:isGovSlackAvailable @case:denial
    Scenario: A member without access learns and changes nothing
      Then "GET /api/v1/slack-app-config" through A with token "m" answers a 403 problem "forbidden"
      And "POST /api/v1/slack-app-config/set" through B with token "m" and '{"clientId":"c","clientSecret":"s","signingSecret":"g"}' answers a 403 problem "forbidden"
      And "DELETE /api/v1/slack-app-config" through A with token "m" answers a 403 problem "forbidden"
      And "GET /api/v1/slack-app-manifest" through B with token "m" answers a 403 problem "forbidden"
      And "GET /api/v1/slack-integration" through A with token "m" answers a 403 problem "forbidden"
      And "POST /api/v1/slack-integration/oauth/redirect" through B with token "m" answers a 403 problem "forbidden"
      And "GET /api/v1/is-gov-slack-available" through A with token "m" answers a 403 problem "forbidden"

    @op:slackAppConfig @op:slackOauthRedirect @case:denial
    Scenario: Without the capability no Slack operation is served and a removal still counts
      Given token "h" connects the Slack workspace "T0ONE" with the app "installation" through A
      When both servers restart with the features "slack" switched off
      Then "GET /api/v1/slack-app-config" through A with token "h" answers a 403 problem "feature-disabled"
      And "GET /slack_oauth" through B with token "h" answers a 403 problem "feature-disabled"
      When Slack tells the address "default" that "T0ONE" app_uninstalled, signed by the app "installation" now, through B, and is answered 200

    @op:slackIntegration @case:success
    Scenario: Only a fresh request of the app itself disconnects its workspace
      Given token "h" connects the Slack workspace "T0ONE" with the app "installation" through A
      When Slack tells the address "default" that "T0ONE" app_uninstalled, signed by the app "first" now, through A, and is answered 401
      And Slack tells the address "default" that "T0ONE" app_uninstalled, signed by the app "installation" 6 minutes ago, through B, and is answered 401
      And Slack tells the address "nobody" that "T0ONE" app_uninstalled, signed by the app "installation" now, through B, and is answered 401
      Then token "h" sends "GET /api/v1/slack-integration" through B
      And it answers 200
      When Slack tells the address "default" that "T0ONE" tokens_revoked, signed by the app "installation" now, through B, and is answered 200
      Then token "h" sends "GET /api/v1/slack-integration" through A
      And it answers a 404 problem "not-found"
      When token "h" sends "GET /api/v1/integrations-count" through B
      Then the answer's slack is '0'
