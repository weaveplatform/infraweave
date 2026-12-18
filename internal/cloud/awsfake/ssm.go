package awsfake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// ssmTarget is the X-Amz-Target of Systems Manager's GetParameter, which
// AWS's JSON protocol posts to / beside STS's form actions.
const ssmTarget = "AmazonSSM.GetParameter"

// parameter is a Systems Manager parameter's value and the one role whose
// sessions may read it, as an identity policy allowing ssm:GetParameter
// on that parameter alone grants it.
type parameter struct {
	value, reader string
}

// AddParameter registers the SecureString parameter name holding value,
// which only sessions of the role readerARN read, replacing a parameter of
// that name.
func (f *Fake) AddParameter(name, value, readerARN string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.parameters[name] = parameter{value: value, reader: readerARN}
}

// post answers a POST to /: Systems Manager's GetParameter by its
// X-Amz-Target, and STS's actions otherwise.
func (f *Fake) post(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Amz-Target") == ssmTarget {
		f.getParameter(w, r)
		return
	}
	f.serve(w, r)
}

// getParameter answers GetParameter to a caller the fake knows, signing
// with the session token its credentials carry, whose role is the
// parameter's reader. As Systems Manager does, every refusal is a 400:
// UnrecognizedClientException for an unknown key or a wrong session
// token, AccessDeniedException for another principal and
// ParameterNotFound for a name no parameter has.
func (f *Fake) getParameter(w http.ResponseWriter, r *http.Request) {
	c := parseCall(r)
	c.Action = "GetParameter"
	defer func() { f.record(c) }()
	var in struct {
		Name string `json:"Name"` //nolint:tagliatelle // the name Systems Manager sets
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Name == "" {
		c.Status, c.Code = ssmError(w, "ValidationException", "1 validation error detected: Value null at 'name' failed to satisfy constraint")
		return
	}
	c.Parameter = in.Name
	f.mu.Lock()
	who, known := f.callers[c.AccessKeyID]
	p, exists := f.parameters[in.Name]
	f.mu.Unlock()
	switch {
	case !known || who.token != "" && who.token != r.Header.Get("X-Amz-Security-Token"):
		c.Status, c.Code = ssmError(w, "UnrecognizedClientException", "The security token included in the request is invalid.")
		return
	case !exists:
		c.RoleARN = who.role
		c.Status, c.Code = ssmError(w, "ParameterNotFound", "")
		return
	case who.role == "" || who.role != p.reader:
		c.RoleARN = who.role
		c.Status, c.Code = ssmError(w, "AccessDeniedException", fmt.Sprintf("User: %s is not authorized to perform: ssm:GetParameter "+
			"on resource: arn:aws:ssm:%s:%s:parameter/%s because no identity-based policy allows the ssm:GetParameter action",
			who.arn, c.Region, who.account, strings.TrimPrefix(in.Name, "/")))
		return
	}
	c.RoleARN, c.Status = who.role, http.StatusOK
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	_ = json.NewEncoder(w).Encode(map[string]any{"Parameter": map[string]any{ // the client gone is its own failure
		"Name": in.Name, "Type": "SecureString", "Value": p.value, "Version": 1,
		"ARN": "arn:aws:ssm:" + c.Region + ":" + who.account + ":parameter/" + strings.TrimPrefix(in.Name, "/"),
	}})
}

// ssmError answers the JSON protocol's error shape with a 400, as Systems
// Manager answers every error a caller causes.
func ssmError(w http.ResponseWriter, code, message string) (int, string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(http.StatusBadRequest)
	body := map[string]string{"__type": code}
	if message != "" {
		body["message"] = message
	}
	_ = json.NewEncoder(w).Encode(body) // the client gone is its own failure
	return http.StatusBadRequest, code
}
