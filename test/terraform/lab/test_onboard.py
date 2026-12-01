"""Onboarding must create the organization and keys through public HTTP alone.

The platform and its identity provider are real HTTPS listeners on two
ports, which check what the server and Dex check: the operator token, the
Origin of every cookie write, the session each step needs, the provider's
password form and the state that returns through the callback.
"""

import http.server
import json
from pathlib import Path
import socket
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import unittest.mock
import urllib.parse

sys.path.insert(0, str(Path(__file__).resolve().parent))
import onboard  # noqa: E402

SECRETS = {
    "operator": {"id": "01JABCDEFGHJKMNPQRSTVWXYZ0", "secret": "operator-s3cret-value"},
    "break_glass": {"login": onboard.BREAK_GLASS_LOGIN, "password": "glass-s3cret-value",
                    "password_hash": "$pbkdf2-sha256$i=600000$c2FsdA$aGFzaA"},
    "idp": {"client_id": "infraweave-lab", "client_secret": "client-s3cret-value", "user_email": "lab-user@example.com",
            "user_password": "user-s3cret-value", "user_password_bcrypt": "$2a$12$hash"},
}
OWNER = "iw-lab-owner"
ACCOUNT_ID = "01JACC0VNTS000000000000000"
SLUG = onboard.organization_slug(OWNER)


def certificate(directory):
    subprocess.run(["openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes",
                    "-days", "1", "-subj", "/CN=127.0.0.1", "-addext", "subjectAltName=IP:127.0.0.1",
                    "-keyout", str(directory / "key.pem"), "-out", str(directory / "cert.pem")],
                   check=True, capture_output=True, timeout=30)
    return directory / "cert.pem", directory / "key.pem"


class World:
    """The state both fakes share, and what each request carried."""

    def __init__(self):
        self.platform = self.issuer = None
        self.organizations, self.claims, self.keys, self.requests = set(), set(), [], []
        self.fail = {}
        self.account_id = ACCOUNT_ID
        self.form = True
        self.callback = None
        self.lock = threading.Lock()


def handler(world, role):
    class Handler(http.server.BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def answer(self, status, body=None, headers=()):
            raw = b"" if body is None else (json.dumps(body).encode() if not isinstance(body, bytes) else body)
            self.send_response(status)
            for key, value in headers:
                self.send_header(key, value)
            if body is not None:
                self.send_header("Content-Type", "application/json" if not isinstance(body, bytes) else "text/html")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

        def read(self):
            raw = self.rfile.read(int(self.headers.get("Content-Length") or 0)).decode()
            kind = self.headers.get("Content-Type", "")
            if "json" in kind:
                return json.loads(raw)
            return {key: values[0] for key, values in urllib.parse.parse_qs(raw).items()}

        def cookie(self):
            return {part.split("=", 1)[0].strip(): part.split("=", 1)[1] for part in
                    (self.headers.get("Cookie") or "").split(";") if "=" in part}

        def route(self, method):
            url = urllib.parse.urlsplit(self.path)
            body = self.read() if method in ("POST", "PUT") else None
            with world.lock:
                world.requests.append({"role": role, "method": method, "path": url.path, "origin": self.headers.get("Origin"),
                                       "idempotency": self.headers.get("Idempotency-Key"), "cookie": self.cookie(),
                                       "authorization": self.headers.get("Authorization")})
            step = (method, url.path)
            if step in world.fail:
                return self.answer(world.fail[step], {"code": "refused", "detail": SECRETS["operator"]["secret"]})
            if role == "idp":
                return self.idp(method, url, body)
            return self.platform(method, url, body)

        def write_origin(self):
            return self.headers.get("Origin") == world.platform

        def session(self):
            return self.cookie().get("__Host-infraweave_session")

        def platform(self, method, url, body):
            operator = self.headers.get("Authorization") == "Bearer op-jwt"
            if method == "GET" and url.path == "/.well-known/openid-configuration":
                return self.answer(200, {"issuer": world.platform})
            if (method, url.path) == ("POST", "/api/v1/auth/token"):
                if body != {"id": SECRETS["operator"]["id"], "secret": SECRETS["operator"]["secret"]}:
                    return self.answer(401, {"code": "unauthorized"})
                return self.answer(200, {"jwt": "op-jwt"})
            if (method, url.path) == ("POST", "/operator/v1/organizations") and operator:
                if body["breakGlass"] != {"login": SECRETS["break_glass"]["login"],
                                          "passwordHash": SECRETS["break_glass"]["password_hash"]} or \
                        body["account"]["slug"] != onboard.ACCOUNT:
                    return self.answer(422, {"code": "invalid"})
                if body["slug"] in world.organizations:
                    return self.answer(409, {"code": "conflict"})
                world.organizations.add(body["slug"])
                return self.answer(201, {"slug": body["slug"]})
            if url.path == "/operator/v1/organizations/" + SLUG and operator:
                if method == "DELETE":
                    if SLUG not in world.organizations:
                        return self.answer(404, {"code": "not-found"})
                    world.organizations.discard(SLUG)
                    return self.answer(200, {"slug": SLUG})
                return self.answer(200 if SLUG in world.organizations else 404, {"slug": SLUG})
            if (method, url.path) == ("POST", "/admin-login/" + SLUG):
                if not self.write_origin() or body != {"login": SECRETS["break_glass"]["login"],
                                                       "password": SECRETS["break_glass"]["password"]}:
                    return self.answer(403, {"code": "forbidden"})
                return self.answer(303, headers=(("Location", "/"),
                                                 ("Set-Cookie", "__Host-infraweave_session=glass; Path=/; Secure")))
            if (method, url.path) == ("POST", "/api/v1/oidc"):
                if self.session() != "glass" or not self.write_origin() or body != {
                        "identityProviderHost": world.issuer, "clientId": SECRETS["idp"]["client_id"],
                        "clientCredentials": SECRETS["idp"]["client_secret"]}:
                    return self.answer(403, {"code": "forbidden"})
                return self.answer(201, {"identityProviderHost": world.issuer})
            if (method, url.path) == ("GET", "/api/v1/organization/identity-providers") and self.session() == "glass":
                return self.answer(200, {"items": [{"id": "01JPROVIDER000000000000000", "kind": "OIDC"}]})
            if (method, url.path) == ("GET", "/auth/login/" + SLUG + "/01JPROVIDER000000000000000"):
                if self.session() != "glass" or urllib.parse.parse_qs(url.query) != {"purpose": ["enable"]}:
                    return self.answer(403, {"code": "forbidden"})
                query = urllib.parse.urlencode({"client_id": SECRETS["idp"]["client_id"], "state": "st4te",
                                                "redirect_uri": world.callback or world.platform + "/auth/oidc/callback",
                                                "code_challenge": "challenge", "code_challenge_method": "S256"})
                return self.answer(302, headers=(("Location", world.issuer + "/auth?" + query),
                                                 ("Set-Cookie", "__Host-infraweave_oidc=st4te; Path=/; Secure")))
            if (method, url.path) == ("GET", "/auth/oidc/callback"):
                query = urllib.parse.parse_qs(url.query)
                if query != {"code": ["c0de"], "state": ["st4te"]} or self.cookie().get("__Host-infraweave_oidc") != "st4te":
                    return self.answer(400, {"code": "invalid-state"})
                return self.answer(303, headers=(("Location", "/"),
                                                 ("Set-Cookie", "__Host-infraweave_session=user; Path=/; Secure")))
            if (method, url.path) == ("GET", "/api/v1/viewer") and self.session() in ("user", "account"):
                return self.answer(200, {"id": "oidc::lab-user"})
            if (method, url.path) == ("GET", "/api/v1/organization/members") and self.session() == "user":
                if url.query != "cursor=next":
                    return self.answer(200, {"items": [{"id": "01JOTHER00000000000000000", "login": "oidc::other",
                                                        "status": "ACTIVE"}], "nextCursor": "next"})
                return self.answer(200, {"items": [{"id": "01JMEMBER00000000000000000", "login": "oidc::lab-user",
                                                    "status": "ACTIVE"}]})
            if (method, url.path) == ("POST", "/api/v1/organization/accounts/lab/claim"):
                if self.session() != "user" or not self.write_origin() or body != {"admin": "01JMEMBER00000000000000000"}:
                    return self.answer(403, {"code": "forbidden"})
                if "lab" in world.claims:
                    return self.answer(409, {"code": "conflict"})
                world.claims.add("lab")
                return self.answer(200, {"slug": "lab"})
            if (method, url.path) == ("GET", "/api/v1/auth/accounts") and self.session() == "user":
                return self.answer(200, [{"id": ACCOUNT_ID, "slug": "lab", "name": "lab"}])
            if (method, url.path) == ("POST", "/api/v1/auth/session/account"):
                if self.session() != "user" or not self.write_origin() or body != {"account": ACCOUNT_ID}:
                    return self.answer(403, {"code": "forbidden"})
                return self.answer(200, {"id": "01JMEMBER00000000000000000"},
                                   headers=(("Set-Cookie", "__Host-infraweave_session=account; Path=/; Secure"),))
            if (method, url.path) == ("GET", "/api/v1/id") and self.session() == "account":
                return self.answer(200, world.account_id)
            if (method, url.path) == ("GET", "/api/v1/spaces") and self.session() == "account":
                return self.answer(200, {"items": [{"id": "lab", "parentSpace": None},
                                                   {"id": "lab-child", "parentSpace": "lab"}]})
            if (method, url.path) == ("POST", "/api/v1/api-keys"):
                if self.session() != "account" or not self.write_origin() or not self.headers.get("Idempotency-Key"):
                    return self.answer(403, {"code": "forbidden"})
                world.keys.append(body)
                index = len(world.keys)
                return self.answer(201, {"id": "01JKEY" + str(index) * 20, "secret": "iwk_key-s3cret-" + str(index)})
            return self.answer(404, {"code": "not-found"})

        def idp(self, method, url, body):
            if method == "GET" and url.path == "/.well-known/openid-configuration":
                return self.answer(200, {"issuer": world.issuer})
            if (method, url.path) == ("GET", "/auth"):
                query = urllib.parse.parse_qs(url.query)
                world.authorize = query
                return self.answer(302, headers=(("Location", "/auth/local/login?back=&state=req1"),))
            if (method, url.path) == ("GET", "/auth/local/login"):
                if not world.form:
                    return self.answer(200, b"<html>no form</html>")
                return self.answer(200, b'<form method="post" action="/auth/local/login?back=&amp;state=req1">'
                                        b'<input name="login"/><input type="password" name="password"/></form>')
            if (method, url.path) == ("POST", "/auth/local/login"):
                if body != {"login": SECRETS["idp"]["user_email"], "password": SECRETS["idp"]["user_password"]}:
                    return self.answer(200, b"<html>Invalid Email Address and password</html>")
                return self.answer(303, headers=(("Location", "/approval?req=req1"),))
            if (method, url.path) == ("GET", "/approval"):
                redirect = world.authorize["redirect_uri"][0]
                return self.answer(303, headers=(("Location", redirect + "?code=c0de&state=" +
                                                  world.authorize["state"][0]),))
            return self.answer(404, {"code": "not-found"})

        def do_GET(self):
            self.route("GET")

        def do_POST(self):
            self.route("POST")

        def do_DELETE(self):
            self.route("DELETE")

    return Handler


class OnboardTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.root = Path(self.temporary.name)
        cert, key = certificate(self.root)
        self.world = World()
        servers = []
        for role in ("platform", "idp"):
            server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler(self.world, role))
            context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            context.load_cert_chain(cert, key)
            server.socket = context.wrap_socket(server.socket, server_side=True)
            threading.Thread(target=server.serve_forever, daemon=True).start()
            servers.append(server)
            self.addCleanup(server.server_close)
            self.addCleanup(server.shutdown)
        self.world.platform = "https://127.0.0.1:" + str(servers[0].server_address[1])
        self.world.issuer = "https://127.0.0.1:" + str(servers[1].server_address[1])
        self.platform = {"public_url": self.world.platform, "idp": {"issuer": self.world.issuer}}
        self.context = ssl.create_default_context(cafile=str(cert))
        self.keys = self.root / "onboarding"
        self.keys.mkdir(mode=0o700)
        self.journaled = []

    def tearDown(self):
        self.temporary.cleanup()

    def onboard(self):
        self.steps = []
        return onboard.onboard(self.keys, self.platform, SECRETS, OWNER,
                               journal=lambda record: self.journaled.append(dict(record)), context=self.context,
                               progress=self.steps.append)

    def test_onboarding_creates_the_organization_and_mints_both_keys(self):
        onboard.wait_ready(self.platform, time.monotonic() + 5, self.context)
        record = self.onboard()
        self.assertEqual(record["organization"], SLUG)
        self.assertEqual(record["status"], "onboarded")
        # The record names the account's ID and its top space, which each
        # Managed pool's spec carries.
        self.assertEqual((record["accountId"], record["space"]), (ACCOUNT_ID, "lab"))
        self.assertEqual((self.journaled[-1]["accountId"], self.journaled[-1]["space"]), (ACCOUNT_ID, "lab"))
        self.assertEqual([entry["status"] for entry in self.journaled], ["creating", "created", "onboarded"])
        self.assertEqual(self.world.organizations, {SLUG})
        self.assertEqual([key["roleBindings"] for key in self.world.keys],
                         [[{"roleID": "worker-pool-controller", "spaceID": "lab"}],
                          [{"roleID": "space-admin", "spaceID": "lab"}]])
        for name, index in (("controller", 1), ("admin", 2)):
            path = self.keys / (name + ".json")
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            self.assertEqual(json.loads(path.read_text())["secret"], "iwk_key-s3cret-" + str(index))
        # Every write to the platform carries its Origin; no key or secret is
        # journaled.
        for request in self.world.requests:
            if request["role"] == "platform" and request["method"] != "GET":
                self.assertEqual(request["origin"], self.world.platform)
        self.assertNotIn("s3cret", json.dumps(self.journaled))
        # Each request's step is reported before it is sent, and no step
        # names a value.
        self.assertEqual(self.steps[:2], ["operator token", "organization create"])
        self.assertIn("account claim", self.steps)
        self.assertEqual(self.steps[-2:], ["controller key", "admin key"])
        self.assertNotIn("s3cret", json.dumps(self.steps))
        # The sign-in round-tripped the platform's PKCE request untouched.
        self.assertEqual(self.world.authorize["code_challenge"], ["challenge"])

        offboarded = onboard.offboard(self.platform, SECRETS, record, context=self.context)
        self.assertEqual(offboarded, {"organization": "absent"})
        self.assertEqual(self.world.organizations, set())
        # A repeated offboarding finds the organization already gone.
        self.assertEqual(onboard.offboard(self.platform, SECRETS, record, context=self.context), {"organization": "absent"})

    def test_each_refused_step_names_the_step_and_status_but_no_secret(self):
        cases = (
            ("operator token", ("POST", "/api/v1/auth/token"), 401),
            ("organization create", ("POST", "/operator/v1/organizations"), 409),
            ("break-glass sign-in", ("POST", "/admin-login/" + SLUG), 429),
            ("identity provider create", ("POST", "/api/v1/oidc"), 422),
            ("member list", ("GET", "/api/v1/organization/members"), 403),
            ("account claim", ("POST", "/api/v1/organization/accounts/lab/claim"), 409),
            ("account ID", ("GET", "/api/v1/id"), 403),
            ("space list", ("GET", "/api/v1/spaces"), 503),
            ("controller key", ("POST", "/api/v1/api-keys"), 403),
        )
        for name, step, status in cases:
            with self.subTest(step=name):
                self.world.organizations.clear()
                self.world.claims.clear()
                self.world.fail = {step: status}
                for path in self.keys.iterdir():
                    path.unlink()
                with self.assertRaises(onboard.Refused) as raised:
                    self.onboard()
                self.assertEqual(str(raised.exception), name + " answered " + str(status))
                self.assertNotIn("s3cret", str(raised.exception))

    def test_an_account_id_other_than_the_switched_accounts_is_refused(self):
        for answered in ("01JACC0VNTS000000000000001", "not-a-ulid"):
            with self.subTest(answered=answered):
                self.world.organizations.clear()
                self.world.claims.clear()
                self.world.account_id = answered
                for path in self.keys.iterdir():
                    path.unlink()
                with self.assertRaisesRegex(onboard.Refused, "^account ID failed$"):
                    self.onboard()
                self.assertEqual(self.world.keys, [])

    def test_a_claim_names_the_member_the_viewer_signed_in_as(self):
        browser = unittest.mock.Mock()
        browser.api.return_value = {"items": [{"id": "01JMEMBER00000000000000000", "login": "oidc::lab-user",
                                               "status": "DEACTIVATED"}]}
        with self.assertRaisesRegex(onboard.Refused, "member list"):
            onboard.member_id(browser, "oidc::lab-user")
        browser.api.return_value = {"items": []}
        with self.assertRaisesRegex(onboard.Refused, "member list"):
            onboard.member_id(browser, "oidc::lab-user")

    def test_a_dropped_read_is_sent_again_and_a_dropped_write_is_not(self):
        browser = onboard.Browser("https://platform.test")
        answer = unittest.mock.MagicMock(status=200, headers={"Content-Type": "application/json"})
        answer.__enter__.return_value = answer
        answer.read.return_value = b'{"items": []}'
        with unittest.mock.patch.object(onboard.time, "sleep"):
            with unittest.mock.patch.object(browser.opener, "open", side_effect=[ConnectionResetError(), answer]) as sent:
                self.assertEqual(browser.api("identity provider list", "GET", "/organization/identity-providers"),
                                 {"items": []})
                self.assertEqual(sent.call_count, 2)
            with unittest.mock.patch.object(browser.opener, "open", side_effect=ConnectionResetError()) as sent:
                with self.assertRaisesRegex(onboard.Refused, "identity provider list failed"):
                    browser.api("identity provider list", "GET", "/organization/identity-providers")
                self.assertEqual(sent.call_count, onboard.READ_ATTEMPTS)
            with unittest.mock.patch.object(browser.opener, "open", side_effect=ConnectionResetError()) as sent:
                with self.assertRaisesRegex(onboard.Refused, r"account claim failed \(ConnectionResetError\)"):
                    browser.api("account claim", "POST", "/organization/accounts/lab/claim", {"admin": "x"})
                self.assertEqual(sent.call_count, 1)

    def test_a_request_that_was_never_sent_is_sent_again_until_the_hostname_settles(self):
        browser = onboard.Browser("https://platform.test")
        answer = unittest.mock.MagicMock(status=201, headers={"Content-Type": "application/json"})
        answer.__enter__.return_value = answer
        answer.read.return_value = b'{}'
        unresolved = urllib.error.URLError(socket.gaierror(-2, "Name or service not known"))
        with unittest.mock.patch.object(onboard.time, "sleep"):
            with unittest.mock.patch.object(browser.opener, "open",
                                            side_effect=[unresolved, ConnectionRefusedError(), answer]) as sent:
                self.assertEqual(browser.api("identity provider create", "POST", "/oidc", {}), {})
                self.assertEqual(sent.call_count, 3)
            clock = iter(range(0, 10_000, 100))
            with unittest.mock.patch.object(onboard.time, "monotonic", side_effect=lambda: next(clock)), \
                    unittest.mock.patch.object(browser.opener, "open", side_effect=unresolved) as sent:
                with self.assertRaisesRegex(onboard.Refused, r"identity provider create failed \(gaierror\)"):
                    browser.api("identity provider create", "POST", "/oidc", {})
                # The clock advances 100 seconds per reading, so the window
                # admits one send per 100 seconds of it and no more.
                self.assertEqual(sent.call_count, onboard.UNSENT_SECONDS // 100 + 1)

    def test_a_second_claim_is_refused(self):
        self.world.claims.add("lab")
        with self.assertRaisesRegex(onboard.Refused, "account claim answered 409"):
            self.onboard()

    def test_the_identity_provider_must_accept_the_user_and_return_to_the_callback(self):
        wrong = dict(SECRETS, idp=dict(SECRETS["idp"], user_password="wrong"))
        with self.assertRaisesRegex(onboard.Refused, "identity provider password answered 200"):
            onboard.onboard(self.keys, self.platform, wrong, OWNER, context=self.context)
        self.world.organizations.clear()
        self.world.form = False
        with self.assertRaisesRegex(onboard.Refused, "identity provider sign-in form"):
            self.onboard()
        self.world.organizations.clear()
        self.world.form = True
        self.world.callback = "https://evil.example/auth/oidc/callback"
        with self.assertRaisesRegex(onboard.Refused, "identity provider return"):
            self.onboard()

    def test_an_untrusted_or_unready_platform_is_refused(self):
        with self.assertRaisesRegex(onboard.Refused, "operator token failed"):
            onboard.onboard(self.keys, self.platform, SECRETS, OWNER, context=ssl.create_default_context())
        closed = {"public_url": "https://127.0.0.1:1", "idp": self.platform["idp"]}
        with self.assertRaisesRegex(onboard.Refused, "platform readiness"):
            onboard.wait_ready(closed, time.monotonic(), self.context)

    def test_a_failed_offboarding_readback_is_refused(self):
        self.world.organizations.add(SLUG)
        self.world.fail = {("DELETE", "/operator/v1/organizations/" + SLUG): 503}
        with self.assertRaisesRegex(onboard.Refused, "organization delete answered 503"):
            onboard.offboard(self.platform, SECRETS, {"organization": SLUG}, context=self.context)

    def test_the_organization_is_derived_from_the_owner(self):
        self.assertEqual(onboard.organization_slug(OWNER), SLUG)
        self.assertRegex(SLUG, r"^iwlab-[0-9a-f]{10}$")
        self.assertNotEqual(onboard.organization_slug("iw-lab-other"), SLUG)


if __name__ == "__main__":
    unittest.main()
