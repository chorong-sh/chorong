package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/chorong-sh/chorong/decide"
)

// quietArchiveLoop hides read threads that went quiet every
// QuietArchiveEvery until ctx is done. It runs in the server, so it works
// with no browser open.
func (s *Server) quietArchiveLoop(ctx context.Context) {
	every := s.QuietArchiveEvery
	if every <= 0 {
		every = time.Minute
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	s.quietArchivePass()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.quietArchivePass()
		}
	}
}

// quietArchivePass archives every thread decide.QuietArchivable picks.
// Each archive is guarded by the thread's last message time, so a
// message that lands meanwhile keeps the thread open.
func (s *Server) quietArchivePass() {
	quiet, err := s.QuietArchive()
	if err != nil {
		s.report(fmt.Errorf("quiet archive: %w", err))
		return
	}
	items, err := s.Backend.List()
	if err != nil {
		s.report(fmt.Errorf("quiet archive: %w", err))
		return
	}
	archived := s.showHiddenAgain(items)
	if quiet <= 0 {
		if archived {
			s.Watcher().Signal()
		}
		return
	}
	now := s.now()
	for i := range items {
		it := &items[i]
		if !decide.QuietArchivable(it, quiet, now) {
			continue
		}
		if _, err := s.Backend.QuietArchive(it.ID, it.LastMessageAt()); err != nil {
			if !errors.Is(err, decide.ErrNewerMessage) {
				s.report(fmt.Errorf("quiet archive %s: %w", it.ID, err))
			}
			continue
		}
		archived = true
		if s.Logf != nil {
			s.Logf("quiet archive hid %s after %s with no new message", it.ID, quiet)
		}
	}
	if archived {
		s.Watcher().Signal()
	}
}

// showHiddenAgain shows again every hidden thread decide.ShowAgain picks
// (a question waiting for my answer, or a recent answer its agent never
// picked up), even with the setting off: such a thread was hidden before
// the quiet archive learned to leave it alone. It reports whether it
// changed any.
func (s *Server) showHiddenAgain(items []decide.Item) bool {
	changed := false
	for i := range items {
		it := &items[i]
		if !decide.ShowAgain(it, s.now()) {
			continue
		}
		if _, err := s.Backend.QuietUnhide(it.ID); err != nil {
			s.report(fmt.Errorf("quiet archive unhide %s: %w", it.ID, err))
			continue
		}
		changed = true
		if s.Logf != nil {
			s.Logf("quiet archive showed %s again: it waits on me or its agent", it.ID)
		}
	}
	return changed
}

type settingsBody struct {
	AutoArchiveQuietMinutes *int `json:"autoArchiveQuietMinutes"`
}

func (s *Server) getSettings(w http.ResponseWriter, _ *http.Request) {
	if s.QuietArchive == nil {
		writeError(w, http.StatusNotFound, "no server settings")
		return
	}
	quiet, err := s.QuietArchive()
	if err != nil {
		fail(w, err, http.StatusInternalServerError)
		return
	}
	m := int(quiet / time.Minute)
	writeJSON(w, http.StatusOK, settingsBody{AutoArchiveQuietMinutes: &m})
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	if s.SetQuietArchive == nil {
		writeError(w, http.StatusNotFound, "no server settings")
		return
	}
	var body settingsBody
	if err := decodeBody(w, r, &body); err != nil {
		fail(w, err, 0)
		return
	}
	if body.AutoArchiveQuietMinutes == nil || !slices.Contains(decide.AutoArchiveQuietChoices, *body.AutoArchiveQuietMinutes) {
		fail(w, badRequest("autoArchiveQuietMinutes must be one of %v", decide.AutoArchiveQuietChoices), 0)
		return
	}
	if err := s.SetQuietArchive(*body.AutoArchiveQuietMinutes); err != nil {
		fail(w, fmt.Errorf("store setting: %w", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, body)
}
