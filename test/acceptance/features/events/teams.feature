@postgres
Feature: Microsoft Teams
  An admin connects an account to teams, with the Teams bot of the account or
  the installation's. What Teams sends counts only when Microsoft signed it for
  the bot in the address and it is from the bot's own tenant.
  ref: decision 0015 § "Slack, Teams and pull requests"

  Rule: An account connects with its own bot or the installation's

    @op:teamsAppConfig @op:teamsAppPackage @op:teamsIntegration @op:teamsConnectCodeCreate @op:teamsAppConfigDelete @op:teamsAppConfigSet @case:failure
    Scenario: Without any bot there is an address for one and nothing else
      Given Microsoft Teams and two infraweave servers, A and B, with no bot of the installation's
      And the accountAdmin key is exchanged through A for token "h"
      When token "h" sends "GET /api/v1/teams-app-config" through A
      Then it answers 200
      And the answer's appID is 'null'
      And the answer's canUpdate is 'true'
      And the answer's canDelete is 'false'
      When token "h" sends "GET /api/v1/teams-app-package" through B
      Then it answers a 409 problem "invalid-state"
      And the problem's detail names "Neither the account nor the installation has a Teams bot"
      When token "h" sends "POST /api/v1/teams-integration/connect-code" through A
      Then it answers a 409 problem "invalid-state"
      When token "h" sends "GET /api/v1/teams-integration" through B
      Then it answers a 404 problem "not-found"
      When token "h" sends "DELETE /api/v1/teams-app-config" through B
      Then it answers a 404 problem "not-found"
      When token "h" sends "POST /api/v1/teams-app-config/set" with '{"tenantID":"example.com","appID":"","clientSecret":""}' through A
      Then it answers a 422 problem "validation-failed"

    @op:teamsAppConfig @op:teamsAppConfigSet @op:teamsAppConfigDelete @op:teamsAppPackage @op:teamsIntegration @op:teamsConnectCodeCreate @case:success
    Scenario: Two accounts in two tenants work on one installation
      Given Microsoft Teams and two infraweave servers, A and B, with a bot of the installation's
      And the accountAdmin key is exchanged through A for token "h"
      And the otherAccount key is exchanged through A for token "o"
      And the tenant of the bot "installation" has the team "Platform" with the channels "deploys"
      And the tenant of the bot "foreign" has the team "Network" with the channels "changes"
      When token "h" sends "GET /api/v1/teams-app-package" through B
      Then it answers 200
      And the answer is an app package of the bot "installation"
      When the bot "installation" is added to the team "Platform", which Teams tells "default" through A, and is answered 200
      Then the bot's last message in "Platform" says "not connected to infraweave yet"
      And the teams of token "h" are eventually ""
      Given token "h" makes a code that connects a team through A
      When somebody tells the bot "installation" "connect {code}" in "deploys" of the team "Platform", which Teams tells "default" through B
      Then the bot's last message in "deploys" says "is connected to infraweave"
      And the teams of token "h" are eventually "Platform: deploys, General"
      And the code is in no log line of A or B, audit entry, event or job
      Given token "o" enters the Teams bot "foreign" through A, and its address is kept as "address"
      When the bot "foreign" is added to the team "Network", which Teams tells "{address}" through B, and is answered 200
      Then the teams of token "o" are eventually "Network: changes, General"
      And the teams of token "h" are eventually "Platform: deploys, General"
      When token "o" sends "POST /api/v1/teams-integration/connect-code" through B
      Then it answers a 409 problem "invalid-state"
      When token "o" sends "DELETE /api/v1/teams-app-config" through A
      Then it answers 200
      And the answer's appID is '"22222222-2222-4222-8222-222222222222"'
      And the teams of token "o" are eventually ""
      And no answer of the scenario, log line of A or B, audit entry or event holds "installation-bot-secret"
      And no answer of the scenario, log line of A or B, audit entry or event holds "foreign-bot-secret"
      And no answer of the scenario, log line of A or B, audit entry or event holds "bot-token-"

  Rule: Only Microsoft's word and an admin's code change a connection

    Background:
      Given Microsoft Teams and two infraweave servers, A and B, with a bot of the installation's
      And the accountAdmin key is exchanged through A for token "h"
      And the otherAccount key is exchanged through A for token "o"
      And the noRole key is exchanged through A for token "m"
      And the tenant of the bot "installation" has the team "Platform" with the channels "deploys"
      And the bot "installation" is added to the team "Platform", which Teams tells "default" through A, and is answered 200

    @op:teamsConnectCodeCreate @op:teamsIntegration @case:failure
    Scenario: A code connects one team, once
      Given token "h" makes a code that connects a team through A
      And somebody tells the bot "installation" "connect {code}" in "deploys" of the team "Platform", which Teams tells "default" through B
      And the tenant of the bot "installation" has the team "Second" with the channels "ops"
      And the bot "installation" is added to the team "Second", which Teams tells "default" through A, and is answered 200
      When somebody tells the bot "installation" "connect {code}" in "ops" of the team "Second", which Teams tells "default" through A
      Then the bot's last message in "ops" says "was used or has expired"
      Given token "o" makes a code that connects a team through B
      When somebody tells the bot "installation" "connect {code}" in "deploys" of the team "Platform", which Teams tells "default" through A
      Then the bot's last message in "deploys" says "already connected"
      And the teams of token "o" are eventually ""
      When somebody tells the bot "installation" "connect {code}" in "ops" of the team "Second", which Teams tells "default" through B
      Then the teams of token "o" are eventually "Second: General, ops"
      And the teams of token "h" are eventually "Platform: deploys, General"

    @op:teamsIntegration @case:success
    Scenario: The channels follow the team
      Given token "h" makes a code that connects a team through A
      And somebody tells the bot "installation" "connect {code}" in "deploys" of the team "Platform", which Teams tells "default" through B
      And the teams of token "h" are eventually "Platform: deploys, General"
      When in the team "Platform" channelCreated with "alerts" and the name "alerts", which Teams tells "default" for the bot "installation" through A
      And in the team "Platform" channelRenamed with "deploys" and the name "releases", which Teams tells "default" for the bot "installation" through B
      Then the teams of token "h" are eventually "Platform: alerts, General, releases"
      When in the team "Platform" channelDeleted with "alerts" and the name "alerts", which Teams tells "default" for the bot "installation" through B
      And in the team "Platform" teamRenamed with "Platform" and the name "Foundation", which Teams tells "default" for the bot "installation" through A
      Then the teams of token "h" are eventually "Foundation: General, releases"
      When the bot "installation" is removed from the team "Platform", which Teams tells "default" through A, and is answered 200
      Then the teams of token "h" are eventually ""

    @op:teamsIntegration @case:denial
    Scenario Outline: A request that is <how> changes nothing
      Given token "h" makes a code that connects a team through A
      And somebody tells the bot "installation" "connect {code}" in "deploys" of the team "Platform", which Teams tells "default" through B
      When a removal of the bot "installation" from the team "Platform" that is <how> is answered <status> through A
      Then the teams of token "h" are eventually "Platform: deploys, General"

      Examples:
        | how                        | status |
        | not signed                 | 401    |
        | signed for another bot     | 401    |
        | expired                    | 401    |
        | signed for another service | 403    |
        | of another address         | 403    |
        | of another tenant          | 403    |

    @op:teamsAppConfig @op:teamsAppConfigSet @op:teamsAppConfigDelete @op:teamsAppPackage @op:teamsIntegration @op:teamsConnectCodeCreate @case:denial
    Scenario: A member without access learns and changes nothing
      Then "GET /api/v1/teams-app-config" through A with token "m" answers a 403 problem "forbidden"
      And "POST /api/v1/teams-app-config/set" through B with token "m" and '{"tenantID":"t","appID":"a","clientSecret":"s"}' answers a 403 problem "forbidden"
      And "DELETE /api/v1/teams-app-config" through A with token "m" answers a 403 problem "forbidden"
      And "GET /api/v1/teams-app-package" through B with token "m" answers a 403 problem "forbidden"
      And "GET /api/v1/teams-integration" through A with token "m" answers a 403 problem "forbidden"
      And "POST /api/v1/teams-integration/connect-code" through B with token "m" answers a 403 problem "forbidden"

    @op:teamsAppConfig @op:teamsIntegration @case:denial
    Scenario: Without the capability no Teams operation is served and a removal still counts
      Given token "h" makes a code that connects a team through A
      And somebody tells the bot "installation" "connect {code}" in "deploys" of the team "Platform", which Teams tells "default" through B
      And the teams of token "h" are eventually "Platform: deploys, General"
      When both servers restart with the features "teams" switched off
      Then "GET /api/v1/teams-app-config" through A with token "h" answers a 403 problem "feature-disabled"
      When the bot "installation" is removed from the team "Platform", which Teams tells "default" through B, and is answered 200
