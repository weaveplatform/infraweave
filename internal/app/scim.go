package app

import (
	"bytes"
	"encoding/json"
	"mime"
	"net/http"
	"strconv"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// scimErrorSchema is the schema URI of a SCIM error.
//
// ref: RFC 7644 § 3.12
const scimErrorSchema = "urn:ietf:params:scim:api:messages:2.0:Error"

// scimAnswers answers a shared control's problem under
// accessapi.SCIMBaseURL as a SCIM error with the problem's status and
// detail, keeping its headers, Retry-After and the rate-limit state among
// them: an identity provider reads SCIM's errors alone, and a 429 or 503
// problem would reach it as a body it cannot read. Every answer the
// service provider writes itself is already SCIM's and passes unchanged.
// It runs inside AccessLog and outside recovery, as webhookAnswers does.
//
// ref: RFC 7644 § 3.12
func scimAnswers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !under(r.URL.Path, accessapi.SCIMBaseURL) {
			next.ServeHTTP(w, r)
			return
		}
		sw := &scimWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		sw.finish()
	})
}

// scimWriter holds back a problem's status and body until finish
// rewrites them; any other answer passes straight through.
type scimWriter struct {
	http.ResponseWriter
	written, problem bool
	code             int
	body             bytes.Buffer
}

func (w *scimWriter) WriteHeader(code int) {
	if w.written {
		return
	}
	w.written, w.code = true, code
	typ, _, _ := mime.ParseMediaType(w.Header().Get("Content-Type"))
	if w.problem = typ == problem.ContentType; !w.problem {
		w.ResponseWriter.WriteHeader(code)
	}
}

func (w *scimWriter) Write(b []byte) (int, error) {
	if !w.written {
		w.WriteHeader(http.StatusOK)
	}
	if w.problem {
		return w.body.Write(b) //nolint:wrapcheck // a bytes.Buffer never fails
	}
	return w.ResponseWriter.Write(b) //nolint:wrapcheck // the listener's own error
}

// finish writes a held problem as a SCIM error.
func (w *scimWriter) finish() {
	if !w.problem {
		return
	}
	var p struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(w.body.Bytes(), &p)
	if p.Detail == "" {
		p.Detail = p.Title
	}
	raw, _ := json.Marshal(map[string]any{ //nolint:errchkjson // strings always marshal
		"schemas": []string{scimErrorSchema},
		"status":  strconv.Itoa(w.code),
		"detail":  p.Detail,
	})
	w.Header().Set("Content-Type", "application/scim+json")
	w.Header().Del("Content-Length")
	w.ResponseWriter.WriteHeader(w.code)
	_, _ = w.ResponseWriter.Write(raw)
}

// Unwrap keeps response-controller deadlines on the shared listener connection.
func (w *scimWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
