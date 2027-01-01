package events

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

var errAddress = errors.New("the machine has no address but loopback for a webhook receiver")

// ownAddress is an address of this machine a webhook may be sent to, which
// loopback is not.
func ownAddress() (netip.Addr, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return netip.Addr{}, fmt.Errorf("read the machine's addresses: %w", err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if addr, ok := netip.AddrFromSlice(n.IP); ok && addr.Unmap().Is4() && addr.Unmap().IsGlobalUnicast() {
				return addr.Unmap(), nil
			}
		}
	}
	return netip.Addr{}, errAddress
}

// received is a request as a receiver got it.
type received struct {
	method, path string
	header       http.Header
	body         []byte
}

// verified reports whether r is signed with secret, as a receiver checks it.
func (r received) verified(secret string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(r.body)
	return hmac.Equal([]byte("sha256="+hex.EncodeToString(mac.Sum(nil))), []byte(r.header.Get("X-Signature-256")))
}

// answer is one a receiver gives. hold keeps the caller waiting until it
// gives up; repeat sends the request's headers and body back, and says is
// the body otherwise.
type answer struct {
	status       int
	after, says  string
	hold, repeat bool
}

// receiver records the requests it gets and answers them from a script,
// whose last answer it repeats.
type receiver struct {
	server *http.Server
	url    string

	mu     sync.Mutex
	script []answer
	got    []received
}

func listen(ctx context.Context, addr netip.Addr) (*receiver, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", netip.AddrPortFrom(addr, 0).String())
	if err != nil {
		return nil, fmt.Errorf("listen for webhooks: %w", err)
	}
	r := &receiver{url: "http://" + l.Addr().String(), script: []answer{{status: http.StatusOK}}}
	routes := chi.NewRouter()
	routes.HandleFunc("/*", r.receive)
	r.server = &http.Server{Handler: routes, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = r.server.Serve(l) }()
	return r, nil
}

func (r *receiver) receive(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return
	}
	r.mu.Lock()
	r.got = append(r.got, received{method: req.Method, path: req.URL.Path, header: req.Header.Clone(), body: body})
	next := r.script[0]
	if len(r.script) > 1 {
		r.script = r.script[1:]
	}
	r.mu.Unlock()
	if next.hold {
		<-req.Context().Done()
		return
	}
	if next.after != "" {
		w.Header().Set("Retry-After", next.after)
	}
	if next.repeat {
		maps.Copy(w.Header(), req.Header)
		w.Header().Del("Content-Length")
	}
	w.WriteHeader(next.status)
	_, _ = io.WriteString(w, next.says)
	if next.repeat {
		_, _ = w.Write(body)
		_ = json.NewEncoder(w).Encode(req.Header)
	}
}

func (r *receiver) answers(script ...answer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.script = script
}

func (r *receiver) requests() []received {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

func (r *receiver) request(n int) (received, error) {
	got := r.requests()
	if n < 1 || n > len(got) {
		return received{}, fmt.Errorf("%w: the receiver got %d requests", harness.ErrStep, len(got))
	}
	return got[n-1], nil
}

// member is the member path of body, whose parts dots separate, as JSON.
func member(body []byte, path string) (string, error) {
	var at any
	if err := json.Unmarshal(body, &at); err != nil {
		return "", fmt.Errorf("decode %q: %w", body, err)
	}
	for part := range strings.SplitSeq(path, ".") {
		object, ok := at.(map[string]any)
		if !ok {
			return "", fmt.Errorf("%w: no %s in %s", harness.ErrStep, path, body)
		}
		at = object[part]
	}
	out, err := json.Marshal(at)
	if err != nil {
		return "", fmt.Errorf("encode %s: %w", path, err)
	}
	return string(out), nil
}
