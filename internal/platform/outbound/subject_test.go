package outbound

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// calls keeps what the transport told it.
type calls []Call

func (c *calls) Record(one Call) { *c = append(*c, one) }

// keeping tells a list of every call until the test ends. Its tests are not
// parallel, because the recorder is the process's.
func keeping(t *testing.T) *calls {
	t.Helper()
	got := &calls{}
	Keep(got)
	t.Cleanup(func() { kept.Store(nil) })
	return got
}

// answering answers every request with status and body, or fails for status 0.
func answering(status int, body string) http.RoundTripper {
	return roundTrip(func(r *http.Request) (*http.Response, error) {
		if status == 0 {
			return nil, errRefused
		}
		w := httptest.NewRecorder()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
		return w.Result(), nil
	})
}

func request(ctx context.Context, t *testing.T, address string, form url.Values) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

// sendFor sends r through rt and answers the body its caller reads.
func sendFor(t *testing.T, rt http.RoundTripper, r *http.Request) string {
	t.Helper()
	resp, err := rt.RoundTrip(r)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestUnitAnObjectStoreWithoutTheObjectWorks(t *testing.T) {
	for body, recorded := range map[string]bool{
		"<Code>NoSuchKey</Code>": true, "<Code>BlobNotFound</Code>": true,
		"<Code>NoSuchBucket</Code>": false, "": false,
	} {
		got := keeping(t)
		sendFor(t, Transport(ObjectStore, answering(http.StatusNotFound, body)), request(t.Context(), t, "https://store.example/k", nil))
		if (len(*got) == 1 && (*got)[0].Succeeded()) != recorded {
			t.Errorf("%q: recorded %+v", body, *got)
		}
	}
}

func TestUnitCallsAreRecordedForTheirSubject(t *testing.T) {
	about := Subject{Account: kernel.NewAccountID(), Kind: "vcs_integration", ID: kernel.NewULID()}
	for name, c := range map[string]struct {
		status            int
		recorded, failed  bool
		code, wantMessage string
	}{
		"answered":     {status: 200, recorded: true},
		"not found":    {status: 404},
		"throttled":    {status: 429},
		"unauthorized": {status: 401, recorded: true, failed: true, code: "401", wantMessage: "the answer"},
		"forbidden":    {status: 403, recorded: true, failed: true, code: "403", wantMessage: "the answer"},
		"broken":       {status: 502, recorded: true, failed: true, code: "502", wantMessage: "the answer"},
		"unreachable":  {status: 0, recorded: true, failed: true, code: "unreachable", wantMessage: "connection refused"},
	} {
		got := keeping(t)
		rt := For(about, Transport(GitLab, answering(c.status, "the answer")))
		if body := sendFor(t, rt, request(t.Context(), t, "https://gitlab.example/api", nil)); c.status != 0 && body != "the answer" {
			t.Errorf("%s: the caller reads %q", name, body)
		}
		if len(*got) != 0 != c.recorded {
			t.Errorf("%s: recorded %+v", name, *got)
			continue
		}
		if !c.recorded {
			continue
		}
		one := (*got)[0]
		if one.Subject != about || one.Failed() != c.failed || one.Succeeded() == c.failed || one.Code != c.code || one.Message != c.wantMessage {
			t.Errorf("%s: recorded %+v", name, one)
		}
	}
}

// TestUnitInstalledSystemsAreRecordedUnderTheirOwnNames keeps a call to one from
// being blamed on the integration it was made for.
func TestUnitInstalledSystemsAreRecordedUnderTheirOwnNames(t *testing.T) {
	got := keeping(t)
	sendFor(t, Transport(GitLab, answering(200, "")), request(About(t.Context(), Subject{Kind: "vcs_integration"}), t, "https://gitlab.example", nil))
	sendFor(t, Transport(ObjectStore, answering(200, "")), request(t.Context(), t, "https://objects.example", nil))
	about := Subject{Account: kernel.NewAccountID(), Kind: "vcs_integration", ID: kernel.NewULID()}
	sendFor(t, Transport(KEK, answering(200, "")), request(About(t.Context(), about), t, "https://keys.example", nil))
	if len(*got) != 2 || (*got)[0].Subject != (Subject{Kind: "objectstore"}) || (*got)[1].Subject != (Subject{Kind: "kek"}) {
		t.Errorf("recorded %+v", *got)
	}
}

func TestUnitACallNobodyWaitsForIsNotAFailure(t *testing.T) {
	got := keeping(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	sendFor(t, Transport(ObjectStore, answering(0, "")), request(ctx, t, "https://objects.example", nil))
	if len(*got) != 0 {
		t.Errorf("recorded %+v", *got)
	}
}

func TestUnitARefusalInASuccessfulAnswer(t *testing.T) {
	refusal := func(answer []byte) string {
		var out struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(answer, &out)
		return out.Error
	}
	got := keeping(t)
	about := Subject{Account: kernel.NewAccountID(), Kind: "slack_integration", ID: kernel.NewULID()}
	for _, body := range []string{`{"error":"token_revoked"}`, `{"ok":true}`} {
		rt := transport{dependency: Slack, next: answering(200, body), refusal: refusal}
		if read := sendFor(t, For(about, rt), request(t.Context(), t, "https://slack.example", nil)); read != body {
			t.Errorf("the caller reads %q", read)
		}
	}
	if len(*got) != 2 || !(*got)[0].Failed() || (*got)[0].Code != "token_revoked" || !(*got)[1].Succeeded() {
		t.Errorf("recorded %+v", *got)
	}
	if rt, ok := Refusing(Slack, refusal).(transport); !ok || rt.refusal == nil || rt.dependency != Slack {
		t.Error("Refusing forgets how the system refuses")
	}
}

// TestUnitHealthErrorIsSanitized sends a credential everywhere a request holds
// one to a system that answers with all of it.
func TestUnitHealthErrorIsSanitized(t *testing.T) {
	got := keeping(t)
	secrets := []string{"header-secret", "basic-secret", "query-secret", "form-secret", "user-secret", "spaced secret"}
	r := request(t.Context(), t, "https://user:user-secret@api.example/?token=query-secret", url.Values{
		"client_secret": {"form-secret"}, "code": {"spaced secret"},
	})
	r.Header.Set("Private-Token", "header-secret")
	r.SetBasicAuth("someone", "basic-secret")
	echoed := strings.Join(secrets, " ") + " spaced+secret " + r.Header.Get("Authorization") + "\x00\xff denied "
	sendFor(t, Transport(Signer, answering(401, echoed+strings.Repeat("é", maxRead))), r)
	if len(*got) != 1 {
		t.Fatalf("recorded %+v", *got)
	}
	message := (*got)[0].Message
	_, encoded, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	for _, secret := range append(secrets, "spaced+secret", encoded, "\x00") {
		if strings.Contains(message, secret) {
			t.Errorf("%q is in %q", secret, message)
		}
	}
	if !strings.Contains(message, "denied") || len([]rune(message)) != maxMessage {
		t.Errorf("the message has %d characters: %q", len([]rune(message)), message)
	}
}
