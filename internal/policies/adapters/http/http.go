package policieshttp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/policies/core/inputs"
	"github.com/weaveplatform/infraweave/internal/policies/core/policy"
)

// ContractPattern is the discovery route on the shared API listener.
const ContractPattern = "/.well-known/policy-contract.json"

// Server publishes policy management and the schema. Authentication, authorization, feature
// gates, rate limits and cache headers belong to the shared listener controls.
type Server struct {
	contract func() ([]byte, error)
	version  func() (string, error)
	svc      *policy.Service
	spaces   accessapi.Spaces
	edges    *edges
}

// edges is what a domain constructed after this one reads for the server,
// which every copy of it shares.
type edges struct{ counts kernel.NotificationCounts }

// BindNotificationCounts makes n what every copy of s counts a policy's open
// notifications through. It runs during construction, before the server
// serves a request.
func (s Server) BindNotificationCounts(n kernel.NotificationCounts) { s.edges.counts = n }

// New serves policy management and reflects the contract at most once per
// domain without caching an authenticated HTTP response.
func New(svc *policy.Service, spaces accessapi.Spaces) Server {
	return Server{contract: sync.OnceValues(func() ([]byte, error) { return encodeContract(inputs.Contract) }), svc: svc, spaces: spaces, edges: &edges{}}
}

func encodeContract(build func() (inputs.ContractDocument, error)) ([]byte, error) {
	c, err := build()
	if err != nil {
		return nil, fmt.Errorf("build policy contract: %w", err)
	}
	b, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("encode policy contract: %w", err)
	}
	return b, nil
}

// Routes registers the root discovery route beside the versioned API.
func (s Server) Routes(r chi.Router) { r.Get(ContractPattern, s.serveContract) }

func (s Server) serveContract(w http.ResponseWriter, r *http.Request) {
	body, err := s.contract()
	if err != nil {
		problem.ResponseError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}
