package awsfake_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
)

// getParameter posts Systems Manager's GetParameter of name to base,
// signed as key with the session token token, and answers the status, the
// error's __type or the parameter's value.
func getParameter(t *testing.T, base, key, token, name string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/", strings.NewReader(`{"Name":"`+name+`","WithDecryption":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Amz-Target", "AmazonSSM.GetParameter")
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	if key != "" {
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+key+"/20261217/eu-west-1/ssm/aws4_request, SignedHeaders=host, Signature=0")
	}
	if token != "" {
		req.Header.Set("X-Amz-Security-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out struct {
		Type      string `json:"__type"` //nolint:tagliatelle // the name Systems Manager sets
		Parameter struct {
			Value string `json:"Value"` //nolint:tagliatelle // the name Systems Manager sets
		} `json:"Parameter"` //nolint:tagliatelle // the name Systems Manager sets
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("GetParameter answered %d %s", resp.StatusCode, body)
	}
	if out.Type != "" {
		return resp.StatusCode, out.Type
	}
	return resp.StatusCode, out.Parameter.Value
}

// A parameter answers its value only to a session of its reader role that
// signs with the session token STS issued it; the role's other sessions'
// keys without that token, another role's session, the caller that
// assumed the role and an unknown key are refused as Systems Manager
// refuses them, each a 400, and every call is recorded.
func TestUnitAParameterIsReadOnlyWithItsRolesCredentials(t *testing.T) {
	f, c := setup(t)
	other := "arn:aws:iam::222222222222:role/other"
	f.AddRole(awsfake.Role{ARN: other, Trusted: []string{serverAcct}})
	f.AddParameter("/fed/token", "the-value", roleARN)
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	reader, err := assume(t.Context(), c, "acme@01J@prod@r")
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := c.AssumeRole(t.Context(), &sts.AssumeRoleInput{RoleArn: aws.String(other), RoleSessionName: aws.String("other")})
	if err != nil {
		t.Fatal(err)
	}
	key, token := aws.ToString(reader.Credentials.AccessKeyId), aws.ToString(reader.Credentials.SessionToken)
	for _, tc := range []struct {
		name, key, token, parameter string
		status                      int
		want                        string
	}{
		{"the reader's session", key, token, "/fed/token", http.StatusOK, "the-value"},
		{"the reader's key without its token", key, "", "/fed/token", http.StatusBadRequest, "UnrecognizedClientException"},
		{
			"another role's session", aws.ToString(stranger.Credentials.AccessKeyId), aws.ToString(stranger.Credentials.SessionToken),
			"/fed/token", http.StatusBadRequest, "AccessDeniedException",
		},
		{"the caller that assumed the role", serverKey, "", "/fed/token", http.StatusBadRequest, "AccessDeniedException"},
		{"an unknown key", strangerKey, "", "/fed/token", http.StatusBadRequest, "UnrecognizedClientException"},
		{"no parameter of the name", key, token, "/fed/none", http.StatusBadRequest, "ParameterNotFound"},
		{"no name", key, token, "", http.StatusBadRequest, "ValidationException"},
	} {
		if status, got := getParameter(t, srv.URL, tc.key, tc.token, tc.parameter); status != tc.status || got != tc.want {
			t.Errorf("%s: GetParameter answered %d %q, want %d %q", tc.name, status, got, tc.status, tc.want)
		}
	}
	var gets []awsfake.Call
	for _, call := range f.Calls() {
		if call.Action == "GetParameter" {
			gets = append(gets, call)
		}
	}
	if len(gets) != 7 || gets[0].Parameter != "/fed/token" || gets[0].RoleARN != roleARN || gets[0].Status != http.StatusOK ||
		gets[0].AccessKeyID != key || gets[0].Region != "eu-west-1" || gets[2].RoleARN != other || gets[2].Code != "AccessDeniedException" {
		t.Fatalf("GetParameter calls = %+v", gets)
	}
	if got := f.Calls(); got[0].Action != "AssumeRole" {
		t.Fatalf("an STS action posted beside GetParameter is answered as STS's: %+v", got[0])
	}
}
