// Package api is the achievements' HTTP surface, for the container network only.
//
//	GET    /healthz
//	GET    /internal/accounts/{account}/achievements[?network=&title=]  X-Internal-Key: neutral JSON
//	DELETE /internal/accounts/{account}/achievements                    X-Internal-Key: account erasure
//	GET    /v1/users/{account}/trophies                                 Bearer <key>: the PS3 trophy shape
//
// The last route is np-trophy's private API contract, byte for byte, so the website's PS3
// trophy page reads it with no change: {"games":[{"communication_id","trophies":[{"id",
// "earned_at","grade"}]}]} for every title mapped on the "np" network, grades as B S G P.
package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/openpak/achievements/internal/service"
)

type Server struct {
	Svc *service.Service
	Key string
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Svc.Store.DB.Ping(r.Context()); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(200)
	})
	mux.HandleFunc("GET /internal/accounts/{account}/achievements", s.auth(s.list))
	mux.HandleFunc("GET /internal/accounts/{account}/achievement-collection", s.auth(s.collection))
	mux.HandleFunc("DELETE /internal/accounts/{account}/achievements", s.auth(s.erase))
	mux.HandleFunc("GET /v1/users/{account}/trophies", s.trophies)
}

func (s *Server) keyOK(got string) bool {
	return s.Key != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.Key)) == 1
}

func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.keyOK(r.Header.Get("X-Internal-Key")) {
			jsonOut(w, http.StatusUnauthorized, map[string]any{"error": "internal key"})
			return
		}
		h(w, r)
	}
}

func jsonOut(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrBadAccount), errors.Is(err, service.ErrBadRequest):
		jsonOut(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
	default:
		jsonOut(w, http.StatusInternalServerError, map[string]any{"error": "storage unavailable"})
	}
}

type jsonUnlock struct {
	ID       string `json:"id"`
	Group    string `json:"group"`
	At       int64  `json:"unlocked_at,omitempty"`
	Progress int    `json:"progress"`
	Grade    string `json:"grade,omitempty"`
	Network  string `json:"network"`
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tus, err := s.Svc.Unlocks(r.Context(), service.Ref{Network: q.Get("network"), Title: q.Get("title")}, r.PathValue("account"), "", q.Get("progress") == "1")
	if err != nil {
		fail(w, err)
		return
	}
	type titleOut struct {
		Title    string       `json:"title"`
		NativeID string       `json:"native_id,omitempty"`
		Unlocks  []jsonUnlock `json:"unlocks"`
	}
	out := []titleOut{}
	for _, t := range tus {
		to := titleOut{Title: t.Title, NativeID: t.NativeID, Unlocks: []jsonUnlock{}}
		for _, u := range t.Unlocks {
			ju := jsonUnlock{ID: u.ID, Group: u.Group, Progress: u.Progress, Grade: u.Grade, Network: u.Network}
			if u.Unlocked != nil {
				ju.At = u.Unlocked.Unix()
			}
			to.Unlocks = append(to.Unlocks, ju)
		}
		out = append(out, to)
	}
	jsonOut(w, 200, map[string]any{"titles": out})
}

func (s *Server) erase(w http.ResponseWriter, r *http.Request) {
	acct := strings.ToLower(r.PathValue("account"))
	if len(acct) != 36 {
		jsonOut(w, http.StatusBadRequest, map[string]any{"error": "invalid account"})
		return
	}
	n, err := s.Svc.Store.Erase(r.Context(), acct)
	if err != nil {
		fail(w, err)
		return
	}
	jsonOut(w, 200, map[string]any{"deleted": n})
}

var letter = map[string]string{"bronze": "B", "silver": "S", "gold": "G", "platinum": "P"}

func (s *Server) trophies(w http.ResponseWriter, r *http.Request) {
	if !s.keyOK(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		jsonOut(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	tus, err := s.Svc.Unlocks(r.Context(), service.Ref{Network: "np"}, r.PathValue("account"), "", false)
	if err != nil {
		fail(w, err)
		return
	}
	type trophy struct {
		ID       int    `json:"id"`
		EarnedAt int64  `json:"earned_at"`
		Grade    string `json:"grade"`
	}
	type game struct {
		CommunicationID string   `json:"communication_id"`
		Trophies        []trophy `json:"trophies"`
	}
	games := []game{}
	for _, t := range tus {
		if t.NativeID == "" {
			continue
		}
		g := game{CommunicationID: t.NativeID, Trophies: []trophy{}}
		for _, u := range t.Unlocks {
			id, err := strconv.Atoi(u.ID)
			if err != nil || u.Unlocked == nil {
				continue
			}
			g.Trophies = append(g.Trophies, trophy{ID: id, EarnedAt: u.Unlocked.Unix(), Grade: letter[u.Grade]})
		}
		if len(g.Trophies) > 0 {
			games = append(games, g)
		}
	}
	sort.Slice(games, func(i, j int) bool { return games[i].CommunicationID < games[j].CommunicationID })
	outGames := games
	jsonOut(w, 200, map[string]any{"games": outGames})
}

func (s *Server) collection(w http.ResponseWriter, r *http.Request) {
	games, err := s.Svc.Collection(r.Context(), r.PathValue("account"))
	if err != nil {
		fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"games": games})
}
