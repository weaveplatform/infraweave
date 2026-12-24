@identity @postgres
Feature: Sign-in through an organization's GitHub OAuth provider
  A GitHub OAuth provider names a GitHub base URL, an OAuth App's client
  ID and sealed secret, and a GitHub organization. A browser signs in
  through the organization's sign-in pages: the start stores the request,
  bound to the browser by the __Host-infraweave_sso cookie, and sends the
  browser to GitHub's authorization page with PKCE S256, the state and the
  scopes read:org and user:email; the GitHub callback consumes it once,
  within 10 minutes, only from that browser. A client signs in through the
  operations: oauthRedirect answers the authorization URL and a temporary
  token, oauthToken redeems GitHub's code with the state and that token
  and answers the session's ID, and oauthUser signs in with a GitHub token
  the client holds, once GitHub's check of the token, authenticated as the
  provider's OAuth App, says the App issued it. The identity is the user's numeric GitHub ID, its login
  and name, its primary verified e-mail and the groups <org>/<team slug>;
  a user without an active membership of the GitHub organization is
  refused, and an admin of it holds organization-admin. GitHub reached at
  github.com reads its API at api.github.com, and GitHub Enterprise Server
  under /api/v3 of its own base URL; the servers reach github.com here
  through a proxy that tunnels it to the scenario's fake.
  ref: decision 0006 § "Human login"

  @op:oauthRedirect @op:oauthToken @case:success
  Scenario Outline: A client signs in with oauthRedirect and oauthToken at <layout>, and an admin of the GitHub organization holds organization-admin
    Given two infraweave servers, A and B, on one database, signing in through GitHub at <layout>
    And the GitHub user "octo" is an admin of the GitHub organization in the teams "ops,dev"
    When the browser asks for GitHub's sign-in through A
    Then GitHub's sign-in is offered
    When GitHub signs "octo" in at the provider URL
    And the browser sends "POST /api/v1/auth/github/token?organization={org}" with '{"code":"{code}","state":"{state}","temporaryToken":"{temporaryToken}"}' through B
    Then the session the last answer names is "octo"'s through GitHub
    And the browser's session is "octo"'s through GitHub with the teams "acme-gh/dev,acme-gh/ops", as an organization admin
    And the viewer through A in the browser answers 200
    When the browser sends "GET /api/v1/organization/identity-providers" through B
    Then it answers 200

    Examples:
      | layout                   |
      | github.com               |
      | GitHub Enterprise Server |

  @op:oauthUser @case:success
  Scenario Outline: A client signs in with a GitHub token it holds at <layout>
    Given two infraweave servers, A and B, on one database, signing in through GitHub at <layout>
    And the GitHub user "mona" is a member of the GitHub organization in the teams "ops"
    And the GitHub user "mona" holds a token kept as "monaToken"
    When the browser sends "POST /api/v1/auth/github/user?organization={org}" with '{"token":"{monaToken}"}' through A
    Then it answers 200
    And the answer's avatarURL is '"https://avatars.example.com/mona"'
    And the browser's session is "mona"'s through GitHub with the teams "acme-gh/ops"
    And the viewer through B in the browser answers 200
    When the browser sends "GET /api/v1/organization/identity-providers" through B
    Then it answers a 403 problem "forbidden"

    Examples:
      | layout                   |
      | github.com               |
      | GitHub Enterprise Server |

  Scenario Outline: A browser signs in through the sign-in pages and the GitHub callback at <layout>
    Given two infraweave servers, A and B, on one database, signing in through GitHub at <layout>
    And the GitHub user "mona" is a member of the GitHub organization
    When the browser starts signing in through GitHub at A
    And GitHub signs "mona" in and sends the browser back to B
    Then the sign-in sends the browser to "/"
    And the browser's session is "mona"'s through GitHub with the teams ""
    When the browser brings the GitHub callback to A again
    Then the sign-in answers 400 with the code "invalid-request"

    Examples:
      | layout                   |
      | github.com               |
      | GitHub Enterprise Server |

  @op:oauthRedirect @op:oauthToken @op:oauthUser @case:denial
  Scenario Outline: A user outside the GitHub organization is refused at <layout> and signs no one in
    Given two infraweave servers, A and B, on one database, signing in through GitHub at <layout>
    And the GitHub user "eve" is <membership> of the GitHub organization
    And the GitHub user "eve" holds a token kept as "eveToken"
    When the browser asks for GitHub's sign-in through A
    And GitHub signs "eve" in at the provider URL
    And the browser sends "POST /api/v1/auth/github/token?organization={org}" with '{"code":"{code}","state":"{state}","temporaryToken":"{temporaryToken}"}' through B
    Then it answers a 403 problem "forbidden"
    When the browser sends "POST /api/v1/auth/github/user?organization={org}" with '{"token":"{eveToken}"}' through A
    Then it answers a 403 problem "forbidden"
    When the browser starts signing in through GitHub at A
    And GitHub signs "eve" in and sends the browser back to A
    Then the sign-in answers 403 with the code "forbidden"
    And no session was signed in through GitHub

    Examples:
      | layout                   | membership       |
      | github.com               | no member        |
      | GitHub Enterprise Server | a pending member |

  @op:oauthUser @case:denial
  Scenario Outline: A GitHub token the provider's OAuth App did not issue signs no one in at <layout>
    Given two infraweave servers, A and B, on one database, signing in through GitHub at <layout>
    And the GitHub user "mona" is an admin of the GitHub organization in the teams "ops"
    And the GitHub user "mona" holds a token another OAuth App issued kept as "appToken"
    And the GitHub user "mona" holds a token no OAuth App issued kept as "personalToken"
    When the browser sends "POST /api/v1/auth/github/user?organization={org}" with '{"token":"{appToken}"}' through A
    Then it answers a 401 problem "unauthenticated"
    When the browser sends "POST /api/v1/auth/github/user?organization={org}" with '{"token":"{personalToken}"}' through B
    Then it answers a 401 problem "unauthenticated"
    And no session was signed in through GitHub

    Examples:
      | layout                   |
      | github.com               |
      | GitHub Enterprise Server |

  @op:oauthRedirect @op:oauthToken @op:oauthUser @case:denial
  Scenario: A tier without the organization feature refuses GitHub's sign-in
    Given two infraweave servers, A and B, on one database, signing in through GitHub at github.com
    And the GitHub user "mona" is a member of the GitHub organization
    And the GitHub user "mona" holds a token kept as "monaToken"
    And the operator key is exchanged through A for token "op"
    When token "op" creates the tier "Gold" with the feature "account-settings" through A
    And token "op" gives the accountAdmin organization the tier "Gold" through A
    And token "op" turns billing on through A
    Then the browser's "POST /api/v1/auth/github/redirect?organization={org}" with '' through B eventually answers a 403 problem "feature-not-in-tier"
    When the browser sends "POST /api/v1/auth/github/token?organization={org}" with '{"code":"c","state":"s","temporaryToken":"t"}' through B
    Then it answers a 403 problem "feature-not-in-tier"
    When the browser sends "POST /api/v1/auth/github/user?organization={org}" with '{"token":"{monaToken}"}' through B
    Then it answers a 403 problem "feature-not-in-tier"
    And no session was signed in through GitHub

  @op:oauthRedirect @case:failure
  Scenario: A disabled provider is not offered, the installation's sole organization is the default, and an unknown one is not found
    Given two infraweave servers, A and B, on one database, signing in through GitHub at github.com
    And the accountAdmin organization's GitHub provider is disabled
    When a client asks for GitHub's sign-in through A
    Then GitHub's sign-in is not offered
    When the browser sends "POST /api/v1/auth/github/redirect" through B
    Then GitHub's sign-in is not offered
    When the browser sends "POST /api/v1/auth/github/redirect?organization=nowhere" through B
    Then it answers a 404 problem "not-found"

  @op:oauthToken @case:failure
  Scenario: A replayed or foreign state, a wrong temporary token, an unknown field and GitHub failing are refused
    Given two infraweave servers, A and B, on one database, signing in through GitHub at github.com
    And the GitHub user "mona" is a member of the GitHub organization
    When the browser asks for GitHub's sign-in through A
    And GitHub signs "mona" in at the provider URL
    And the browser sends "POST /api/v1/auth/github/token?organization={org}" with '{"code":"{code}","state":"{state}","temporaryToken":"wrong"}' through B
    Then it answers a 401 problem "unauthenticated"
    When the browser sends "POST /api/v1/auth/github/token?organization={org}" with '{"code":"{code}","state":"{state}","temporaryToken":"{temporaryToken}","extra":true}' through B
    Then it answers a 400 problem "invalid-request"
    When the browser sends "POST /api/v1/auth/github/token?organization={org}" with '{"code":"{code}","state":"{state}","temporaryToken":"{temporaryToken}"}' through B
    Then it answers 200
    When the browser sends "POST /api/v1/auth/github/token?organization={org}" with '{"code":"{code}","state":"{state}","temporaryToken":"{temporaryToken}"}' through A
    Then it answers a 401 problem "unauthenticated"
    When the browser asks for GitHub's sign-in through A
    And GitHub signs "mona" in at the provider URL
    And the browser sends "POST /api/v1/auth/github/token?organization={org}" with '{"code":"replayed","state":"{state}","temporaryToken":"{temporaryToken}"}' through B
    Then it answers a 401 problem "unauthenticated"
    When the browser asks for GitHub's sign-in through A
    And GitHub signs "mona" in at the provider URL
    And GitHub answers its next "/user/emails" with a server error
    And the browser sends "POST /api/v1/auth/github/token?organization={org}" with '{"code":"{code}","state":"{state}","temporaryToken":"{temporaryToken}"}' through B
    Then it answers a 502 problem "upstream-error"

  @op:oauthUser @case:failure
  Scenario: An unknown token, no token and GitHub failing are refused
    Given two infraweave servers, A and B, on one database, signing in through GitHub at GitHub Enterprise Server
    And the GitHub user "mona" is a member of the GitHub organization
    And the GitHub user "mona" holds a token kept as "monaToken"
    When the browser sends "POST /api/v1/auth/github/user?organization={org}" with '{"token":"gho_unknown"}' through A
    Then it answers a 401 problem "unauthenticated"
    When the browser sends "POST /api/v1/auth/github/user?organization={org}" with '{"token":""}' through A
    Then it answers a 401 problem "unauthenticated"
    Given GitHub answers its next "/applications/" with a server error
    When the browser sends "POST /api/v1/auth/github/user?organization={org}" with '{"token":"{monaToken}"}' through A
    Then it answers a 502 problem "upstream-error"
    Given GitHub answers its next "/user" with a server error
    When the browser sends "POST /api/v1/auth/github/user?organization={org}" with '{"token":"{monaToken}"}' through A
    Then it answers a 502 problem "upstream-error"
    Given GitHub answers its next "/user/teams" with a body that is not JSON
    When the browser sends "POST /api/v1/auth/github/user?organization={org}" with '{"token":"{monaToken}"}' through A
    Then it answers a 502 problem "upstream-error"
    And no session was signed in through GitHub
