"""Onboard a cloud lab platform's organization through its public HTTP API.

The platform's database is private, so the organization, its account and
the worker pools' API keys come only through the paths a customer uses: an
operator key creates the organization with a break-glass credential, the
break-glass session configures the lab identity provider, the provider's
test user enables it and claims the account, and that user's session in the
account mints the keys. Redirects are never followed implicitly: each hop is
checked to stay on the platform or the identity provider. No secret reaches
an argument, a log, the journal or an exception, which names only the step
and the HTTP status.
"""

import hashlib
import html.parser
import http.cookiejar
import json
import os
import re
import socket
import ssl
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid

# The identity provider's sign-in takes at most a redirect to its
# connector, the form, and a redirect back through its approval.
MAX_HOPS = 10
READY_INTERVAL = 5
TIMEOUT = 30
BODY_LIMIT = 1 << 20
# A read that never reaches the platform is sent again; the load balancer
# in front of a cloud platform drops an occasional connection.
READ_ATTEMPTS = 3
# A request that was never sent, because its host did not resolve or
# refused the connection, is sent again whatever its method, for as long
# as a resolver may cache the platform's hostname as absent: readiness
# passes on the first resolver that answers, and others keep the negative
# answer they cached before the record existed for up to the zone's
# negative TTL: the lesser of its SOA record's TTL and minimum, 300
# seconds on the Azure and Google zones and 900 on the Route 53 one.
UNSENT_SECONDS = 930
UNSENT_INTERVAL = 10
# The account the batch's pools register in.
ACCOUNT = "lab"
BREAK_GLASS_LOGIN = "lab-break-glass"
ULID = re.compile(r"[0-7][0-9A-HJKMNP-TV-Z]{25}")


class Refused(RuntimeError):
    """A step the platform or identity provider did not complete."""

    def __init__(self, step, status=None, cause=None):
        # A transport failure names only its exception class, which says
        # why without quoting a host, URL or body.
        super().__init__(step + (" answered " + str(status) if status is not None else " failed") +
                         (" (" + type(cause).__name__ + ")" if cause is not None else ""))
        self.step, self.status = step, status


def organization_slug(owner):
    """The batch's organization: derived from the owner, so a retried down
    finds the organization a failed up created."""
    return "iwlab-" + hashlib.sha256(owner.encode()).hexdigest()[:10]


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


class Browser:
    """One cookie jar against the platform and its identity provider."""

    def __init__(self, public_url, context=None, unsent_seconds=UNSENT_SECONDS, progress=None):
        self.public_url = public_url.rstrip("/")
        self.progress = progress
        self.unsent_seconds = unsent_seconds
        self.jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(
            _NoRedirect, urllib.request.HTTPCookieProcessor(self.jar),
            urllib.request.HTTPSHandler(context=context or ssl.create_default_context()))

    def send(self, step, method, url, body=None, form=None, token=None, expect=(200,)):
        """Send one request; answer its status, headers and parsed body.

        A write carries the platform's Origin, which a cookie-authenticated
        write needs and a bearer one ignores.
        """
        if self.progress:
            self.progress(step)
        headers = {"Accept": "application/json"}
        data = None
        if body is not None:
            data, headers["Content-Type"] = json.dumps(body).encode(), "application/json"
        elif form is not None:
            data, headers["Content-Type"] = urllib.parse.urlencode(form).encode(), "application/x-www-form-urlencoded"
        if method != "GET":
            headers["Origin"] = self.public_url
        if method == "POST" and url.startswith(self.public_url + "/api/"):
            headers["Idempotency-Key"] = str(uuid.uuid4())
        if token:
            headers["Authorization"] = "Bearer " + token
        request = urllib.request.Request(url, data=data, method=method, headers=headers)
        attempt, unsent_until = 0, time.monotonic() + self.unsent_seconds
        while True:
            try:
                response = self.opener.open(request, timeout=TIMEOUT)
            except urllib.error.HTTPError as error:
                response = error
            except OSError as error:
                cause = getattr(error, "reason", error)
                if isinstance(cause, (socket.gaierror, ConnectionRefusedError)):
                    if time.monotonic() >= unsent_until:
                        raise Refused(step, cause=cause) from None
                    time.sleep(UNSENT_INTERVAL)
                    continue
                # Only a read is sent twice: a write may have landed.
                attempt += 1
                if method != "GET" or attempt == READ_ATTEMPTS:
                    raise Refused(step, cause=cause) from None
                time.sleep(attempt)
                continue
            except ValueError as error:
                raise Refused(step, cause=error) from None
            break
        with response:
            status, answered = response.status, response.headers
            raw = response.read(BODY_LIMIT)
        if status not in expect:
            raise Refused(step, status)
        try:
            parsed = json.loads(raw) if raw and "json" in (answered.get("Content-Type") or "") else raw
        except json.JSONDecodeError:
            raise Refused(step, status) from None
        return status, answered, parsed

    def api(self, step, method, path, body=None, token=None, expect=(200, 201)):
        return self.send(step, method, self.public_url + "/api/v1" + path, body=body, token=token, expect=expect)[2]

    def operator(self, step, method, path, body=None, token=None, expect=(200, 201)):
        return self.send(step, method, self.public_url + "/operator/v1" + path, body=body, token=token, expect=expect)[2]

    def has_session(self):
        return any(cookie.name.endswith("infraweave_session") for cookie in self.jar)


class _Form(html.parser.HTMLParser):
    """The first form of a page: its action and its named inputs."""

    def __init__(self):
        super().__init__()
        self.action, self.fields, self.seen = None, {}, False

    def handle_starttag(self, tag, attrs):
        attrs = dict(attrs)
        if tag == "form" and not self.seen:
            self.seen, self.action = True, attrs.get("action")
        elif tag == "input" and self.seen and attrs.get("name"):
            self.fields[attrs["name"]] = attrs.get("value") or ""


def sign_in(browser, start, login, password):
    """Play the browser from the platform's sign-in start to its callback.

    The start redirects to the identity provider; its pages are followed and
    its password form filled until a redirect leaves its host, which must be
    the platform's callback. The callback sets the session cookie.
    """
    _, headers, _ = browser.send("sign-in start", "GET", start, expect=(302, 303))
    url = urllib.parse.urljoin(start, headers.get("Location", ""))
    issuer = urllib.parse.urlsplit(url).netloc
    if issuer == urllib.parse.urlsplit(browser.public_url).netloc:
        raise Refused("sign-in start")
    for _ in range(MAX_HOPS):
        status, headers, page = browser.send("identity provider sign-in", "GET", url, expect=(200, 302, 303))
        if status in (302, 303):
            url = urllib.parse.urljoin(url, headers.get("Location", ""))
        else:
            form = _Form()
            form.feed(page.decode("utf-8", "replace") if isinstance(page, bytes) else str(page))
            if not {"login", "password"} <= set(form.fields):
                raise Refused("identity provider sign-in form")
            form.fields.update(login=login, password=password)
            status, headers, _ = browser.send("identity provider password", "POST", urllib.parse.urljoin(url, form.action or url),
                                              form=form.fields, expect=(302, 303))
            url = urllib.parse.urljoin(url, headers.get("Location", ""))
        if urllib.parse.urlsplit(url).netloc != issuer:
            break
    else:
        raise Refused("identity provider redirects")
    if not url.startswith(browser.public_url + "/auth/oidc/callback?"):
        raise Refused("identity provider return")
    browser.send("sign-in callback", "GET", url, expect=(302, 303))
    if not browser.has_session():
        raise Refused("sign-in session")


def wait_ready(platform, deadline, context=None):
    """Wait until the platform's public listener and its identity provider
    answer their discovery documents through verified TLS: a certificate
    the cloud is still issuing reads as not yet ready."""
    public_url = platform["public_url"]
    for url in (public_url.rstrip("/") + "/.well-known/openid-configuration",
                platform["idp"]["issuer"].rstrip("/") + "/.well-known/openid-configuration"):
        while True:
            try:
                # Readiness waits out an unresolved hostname to its own deadline.
                Browser(public_url, context, unsent_seconds=0).send("platform readiness", "GET", url)
                break
            except Refused:
                if time.monotonic() >= deadline:
                    raise Refused("platform readiness") from None
                time.sleep(READY_INTERVAL)


def write_private(path, value):
    with open(path, "x", opener=lambda name, flags: os.open(name, flags, 0o600)) as output:
        json.dump(value, output)


def onboard(directory, platform, secrets, owner, journal=None, context=None, progress=None):
    """Create the batch's organization and account and mint its pool keys.

    The returned record names the account's ID (accountId) and its top
    space's slug (space), which every Managed pool's spec carries.
    directory receives controller.json and admin.json, each 0600 with the
    key's id and secret. journal, when given, is called with the record as
    it grows, so a failed onboarding is offboarded. progress, when given, is
    called with each request's step name before it is sent.
    """
    public_url, issuer = platform["public_url"], platform["idp"]["issuer"]
    browser = Browser(public_url, context, progress=progress)
    slug = organization_slug(owner)
    record = {"organization": slug, "account": ACCOUNT, "status": "creating"}
    (journal or (lambda value: None))(record)
    operator = secrets["operator"]
    token = browser.api("operator token", "POST", "/auth/token", {"id": operator["id"], "secret": operator["secret"]})["jwt"]
    glass = secrets["break_glass"]
    browser.operator("organization create", "POST", "/organizations", {
        "slug": slug, "name": "infraweave lab " + slug, "account": {"slug": ACCOUNT, "name": "lab"},
        "breakGlass": {"login": glass["login"], "passwordHash": glass["password_hash"]}}, token=token)
    record["status"] = "created"
    (journal or (lambda value: None))(record)

    browser.send("break-glass sign-in", "POST", public_url.rstrip("/") + "/admin-login/" + slug,
                 form={"login": glass["login"], "password": glass["password"]}, expect=(303,))
    if not browser.has_session():
        raise Refused("break-glass session")
    idp = secrets["idp"]
    browser.api("identity provider create", "POST", "/oidc", {
        "identityProviderHost": issuer, "clientId": idp["client_id"], "clientCredentials": idp["client_secret"]})
    providers = browser.api("identity provider list", "GET", "/organization/identity-providers")["items"]
    matching = [p["id"] for p in providers if p.get("kind") == "OIDC"]
    if len(matching) != 1:
        raise Refused("identity provider list")

    # The enabling sign-in replaces the break-glass session with the test
    # user's, the provider's admin login.
    sign_in(browser, public_url.rstrip("/") + "/auth/login/" + slug + "/" + urllib.parse.quote(matching[0]) +
            "?purpose=enable", idp["user_email"], idp["user_password"])
    # The viewer's id is its login; a claim names the member's ULID, which
    # only the organization's member list carries beside the login.
    login = browser.api("viewer", "GET", "/viewer")["id"]
    member = member_id(browser, login)
    browser.api("account claim", "POST", "/organization/accounts/" + ACCOUNT + "/claim", {"admin": member})
    accounts = [a["id"] for a in browser.api("account list", "GET", "/auth/accounts") if a.get("slug") == ACCOUNT]
    if len(accounts) != 1:
        raise Refused("account list")
    browser.api("account session", "POST", "/auth/session/account", {"account": accounts[0]})
    # A Managed pool's spec.account must equal what /id answers for the
    # controller's key, and its spec.space names a space by slug.
    account_id = browser.api("account ID", "GET", "/id")
    if account_id != accounts[0] or not isinstance(account_id, str) or not ULID.fullmatch(account_id):
        raise Refused("account ID")
    roots = [s.get("id") for s in browser.api("space list", "GET", "/spaces")["items"] if s.get("parentSpace") is None]
    if len(roots) != 1 or not isinstance(roots[0], str) or not roots[0]:
        raise Refused("space list")
    space = roots[0]

    keys = {}
    for name, role in (("controller", "worker-pool-controller"), ("admin", "space-admin")):
        key = browser.api(name + " key", "POST", "/api-keys", {
            "name": "lab " + name, "teams": [], "roleBindings": [{"roleID": role, "spaceID": space}]})
        if not key.get("id") or not key.get("secret"):
            raise Refused(name + " key")
        write_private(directory / (name + ".json"), {"id": key["id"], "secret": key["secret"]})
        keys[name] = key["id"]
    record.update(status="onboarded", keys=keys, accountId=account_id, space=space)
    (journal or (lambda value: None))(record)
    return record


def member_id(browser, login):
    """Return the ULID of the one active organization member signed in as login."""
    found, cursor = [], None
    while True:
        page = browser.api("member list", "GET", "/organization/members" +
                           ("?cursor=" + urllib.parse.quote(cursor) if cursor else ""))
        found += [m["id"] for m in page["items"] if m.get("login") == login and m.get("status") == "ACTIVE"]
        cursor = page.get("nextCursor")
        if not cursor:
            break
    if len(found) != 1 or not ULID.fullmatch(found[0]):
        raise Refused("member list")
    return found[0]


def offboard(platform, secrets, record, context=None):
    """Delete the batch's organization, and with it every key and session,
    then read its absence back."""
    browser = Browser(platform["public_url"], context)
    operator = secrets["operator"]
    token = browser.api("operator token", "POST", "/auth/token", {"id": operator["id"], "secret": operator["secret"]})["jwt"]
    path = "/organizations/" + urllib.parse.quote(record["organization"])
    browser.operator("organization delete", "DELETE", path, token=token, expect=(200, 404))
    browser.operator("organization readback", "GET", path, token=token, expect=(404,))
    return {"organization": "absent"}
