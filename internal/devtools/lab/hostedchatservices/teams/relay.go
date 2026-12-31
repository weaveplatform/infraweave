package teams

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/test/lab/chatlive"
)

// readInterval spaces the reads of the channel: Teams takes about one a second
// of an app.
//
// ref: https://learn.microsoft.com/en-us/graph/throttling-limits#microsoft-teams-service-limits
const readInterval = 1500 * time.Millisecond

// bodyLimit bounds a request's body.
const bodyLimit = 1 << 20

// relay stands between a run and Microsoft. standIn is the client secret the
// run's server holds, which only this relay takes.
type relay struct {
	run

	entrance *entrance
	channel  string
	standIn  string

	// reading admits one read at a time, and read is when the last began.
	reading sync.Mutex
	read    time.Time
}

func (r run) relay(e *entrance, channel string) http.Handler {
	s := &relay{run: r, entrance: e, channel: channel, standIn: "run-" + rand.Text()}
	r.h.Secret(s.standIn)
	m := chi.NewRouter()
	m.Post("/{tenant}/oauth2/v2.0/token", s.token)
	m.Get(chatlive.BotPath, func(w http.ResponseWriter, _ *http.Request) {
		answer(w, http.StatusOK, chatlive.Bot{Tenant: r.login.tenant, App: r.login.app, Secret: s.standIn})
	})
	m.Get(chatlive.MessagesPath, s.messages)
	m.Put(chatlive.ServerPath, func(w http.ResponseWriter, req *http.Request) {
		if in, ok := decoded[chatlive.Server](w, req); ok {
			done(w, http.StatusBadRequest, e.attach(in.Address))
		}
	})
	m.Put(chatlive.AppPath, func(w http.ResponseWriter, req *http.Request) {
		done(w, http.StatusBadGateway, r.install(req.Context()))
	})
	m.Delete(chatlive.AppPath, func(w http.ResponseWriter, req *http.Request) {
		done(w, http.StatusBadGateway, r.uninstall(req.Context()))
	})
	m.Post(chatlive.ChannelsPath, func(w http.ResponseWriter, req *http.Request) {
		in, ok := decoded[chatlive.Channel](w, req)
		if !ok {
			return
		}
		c, err := r.create(req.Context(), in.Name)
		if err != nil {
			done(w, http.StatusBadGateway, err)
			return
		}
		answer(w, http.StatusOK, c)
	})
	m.Delete(chatlive.ChannelsPath, func(w http.ResponseWriter, req *http.Request) {
		if in, ok := decoded[chatlive.Channel](w, req); ok {
			done(w, http.StatusBadGateway, r.drop(req.Context(), in.ID))
		}
	})
	return m
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func done(w http.ResponseWriter, status int, err error) {
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	answer(w, http.StatusOK, struct{}{})
}

func decoded[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	var in T
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyLimit)).Decode(&in)
	if err != nil {
		http.Error(w, "the request cannot be read", http.StatusBadRequest)
	}
	return in, err == nil
}

// token signs the run's server in as the bot, for the bot's own API alone.
func (s *relay) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)
	refuse := func(status int, code, why string) {
		answer(w, status, map[string]string{"error": code, "error_description": why})
	}
	if chi.URLParam(r, "tenant") != s.login.tenant || r.PostFormValue("client_id") != s.login.app || r.PostFormValue("client_secret") != s.standIn {
		refuse(http.StatusUnauthorized, "invalid_client", "The relay takes only the run's own bot.")
		return
	}
	if r.PostFormValue("scope") != forBot {
		refuse(http.StatusBadRequest, "invalid_scope", "The relay signs in to the bot API alone.")
		return
	}
	t, err := s.login.GetToken(r.Context(), policy.TokenRequestOptions{Scopes: []string{forBot}})
	if refused, ok := errors.AsType[*refusal](err); ok {
		refuse(refused.status, refused.code, refused.message)
		return
	}
	if err != nil {
		refuse(http.StatusBadGateway, "temporarily_unavailable", "The relay could not reach Microsoft.")
		return
	}
	answer(w, http.StatusOK, map[string]any{"token_type": "Bearer", "access_token": t.Token, "expires_in": int(t.ExpiresOn.Sub(s.h.Now()).Seconds())})
}

func (s *relay) messages(w http.ResponseWriter, r *http.Request) {
	s.reading.Lock()
	defer s.reading.Unlock()
	if wait := readInterval - s.h.Now().Sub(s.read); !s.read.IsZero() && wait > 0 {
		if err := s.h.Wait(r.Context(), wait); err != nil {
			return
		}
	}
	var all []chatlive.Message
	err := s.again(r.Context(), func() (err error) {
		s.read = s.h.Now()
		all, err = s.graph.Messages(r.Context(), s.channel)
		return err //nolint:wrapcheck // names Microsoft Graph
	})
	if err != nil {
		done(w, http.StatusBadGateway, err)
		return
	}
	answer(w, http.StatusOK, append([]chatlive.Message{}, all...))
}
