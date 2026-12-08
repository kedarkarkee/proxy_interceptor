package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/kedarkarkee/proxy_interceptor/internal/update"
)

// Updater is the part of *update.Updater the API needs (faked in tests).
type Updater interface {
	Status() update.Status
	Check(ctx context.Context) error
	Install(ctx context.Context) (relaunch func() error, err error)
}

func (s *Server) updateRoutes() {
	s.mux.HandleFunc("GET /api/update", s.handleUpdateStatus)
	s.mux.HandleFunc("POST /api/update/check", s.handleUpdateCheck)
	s.mux.HandleFunc("POST /api/update/install", s.handleUpdateInstall)
}

func (s *Server) updateStatus() *update.Status {
	if s.Updater == nil {
		return nil
	}
	st := s.Updater.Status()
	return &st
}

func (s *Server) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if s.Updater == nil {
		httpError(w, http.StatusNotImplemented, errors.New("updates not available"))
		return
	}
	writeJSON(w, s.Updater.Status())
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if s.Updater == nil {
		httpError(w, http.StatusNotImplemented, errors.New("updates not available"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	_ = s.Updater.Check(ctx) // errors are reported in the status
	writeJSON(w, s.Updater.Status())
}

// handleUpdateInstall starts the download in the background; the UI polls
// /api/status (update.state, downloaded/total). When the new version is in
// place, the app starts it and quits.
func (s *Server) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	if s.Updater == nil {
		httpError(w, http.StatusNotImplemented, errors.New("updates not available"))
		return
	}
	st := s.Updater.Status()
	if !st.CanInstall {
		reason := st.InstallBlocker
		if reason == "" {
			reason = "no update available"
		}
		httpError(w, http.StatusConflict, errors.New(reason))
		return
	}
	if st.State != update.StateIdle {
		httpError(w, http.StatusConflict, errors.New("an update is already in progress"))
		return
	}
	go func() {
		relaunch, err := s.Updater.Install(context.Background())
		if err != nil {
			if s.Log != nil {
				s.Log.Warn("update failed", "err", err)
			}
			return
		}
		time.Sleep(700 * time.Millisecond) // let the UI show "restarting"
		if err := relaunch(); err != nil && s.Log != nil {
			s.Log.Warn("relaunch failed", "err", err)
		}
		if s.Quit != nil {
			s.Quit()
		}
	}()
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]bool{"started": true})
}
