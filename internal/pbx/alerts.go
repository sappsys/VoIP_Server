package pbx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/sappsys/VoIP_Server/internal/guard"
	"github.com/sappsys/VoIP_Server/internal/store"
	"github.com/sappsys/VoIP_Server/internal/trunk"
)

// trunkWatch notices trunks that stay down. It is used by one goroutine.
type trunkWatch struct {
	down map[int]time.Time // since when
	told map[int]bool
}

// trunkAlert is sent to the webhook as JSON.
type trunkAlert struct {
	Event  string    `json:"event"` // trunk_down, trunk_up or test
	Trunk  string    `json:"trunk"`
	State  string    `json:"state"`
	Detail string    `json:"detail,omitempty"`
	Since  time.Time `json:"since"`
	Text   string    `json:"text"`
}

// check compares the state of the trunks with last time and returns what to tell.
func (w *trunkWatch) check(trunks []trunk.Status, after time.Duration, now time.Time) []trunkAlert {
	if w.down == nil {
		w.down, w.told = map[int]time.Time{}, map[int]bool{}
	}
	var alerts []trunkAlert
	seen := map[int]bool{}
	for _, t := range trunks {
		seen[t.ID] = true
		switch {
		case t.State == trunk.StateUnreachable || t.State == trunk.StateRegisterFailed:
			since, known := w.down[t.ID]
			if !known {
				since = now
				w.down[t.ID] = now
			}
			if !w.told[t.ID] && now.Sub(since) >= after {
				w.told[t.ID] = true
				alerts = append(alerts, trunkAlert{Event: "trunk_down", Trunk: t.Name, State: t.State, Detail: t.Detail, Since: since,
					Text: downText(t.Name, since, t.State)})
			}
		case t.State == trunk.StateChecking && !w.down[t.ID].IsZero():
			// no news yet
		default:
			if since := w.down[t.ID]; w.told[t.ID] && t.Connected() {
				alerts = append(alerts, trunkAlert{Event: "trunk_up", Trunk: t.Name, State: t.State, Detail: t.Detail, Since: now,
					Text: fmt.Sprintf("Trunk %s is working again. It was down for %s.", t.Name, now.Sub(since).Round(time.Second))})
			}
			delete(w.down, t.ID)
			delete(w.told, t.ID)
		}
	}
	for id := range w.down {
		if !seen[id] {
			delete(w.down, id)
			delete(w.told, id)
		}
	}
	return alerts
}

// watchTrunks tells the administrator when a trunk goes down and comes back.
func (s *Server) watchTrunks(ctx context.Context) {
	var w trunkWatch
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		o, err := s.store.Options()
		if err != nil {
			continue
		}
		s.checkTrunks(&w, o)
	}
}

func (s *Server) checkTrunks(w *trunkWatch, o store.Options) {
	trunks := s.trunk.Status()
	alerts := w.check(trunks, time.Duration(o.AlertAfterMinutes)*time.Minute, time.Now())
	var down []string
	for _, t := range trunks {
		if w.told[t.ID] {
			down = append(down, downText(t.Name, w.down[t.ID], t.State))
		}
	}
	s.trunksDown.Store(&down)
	for _, a := range alerts {
		s.log.Warn("trunk alert", "event", a.Event, "trunk", a.Trunk, "state", a.State, "detail", a.Detail)
		go func() {
			if err := s.sendAlert(o, a); err != nil {
				s.log.Warn("alert not delivered", "event", a.Event, "error", err)
			}
		}()
	}
}

func downText(name string, since time.Time, state string) string {
	return fmt.Sprintf("Trunk %s has been down since %s: %s.", name, since.Format("15:04 on 2 January"), state)
}

// TrunksDown describes the trunks that are down now, for the web pages.
func (s *Server) TrunksDown() []string {
	if p := s.trunksDown.Load(); p != nil {
		return *p
	}
	return nil
}

// sendAlert delivers an alert to the webhook and to the extensions in the settings.
func (s *Server) sendAlert(o store.Options, a trunkAlert) error {
	var errs []error
	for _, ext := range o.AlertExtensions {
		if s.extensions()[ext] == nil {
			errs = append(errs, fmt.Errorf("there is no extension %s", ext))
			continue
		}
		errs = append(errs, s.msgs.SendText("pbx", ext, a.Text))
	}
	if o.AlertWebhook != "" {
		errs = append(errs, postJSON(o.AlertWebhook, a))
	}
	return errors.Join(errs...)
}

func postJSON(url string, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 10 * time.Second}
	res, err := client.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
	if res.StatusCode >= 300 {
		return fmt.Errorf("the webhook answered %s", res.Status)
	}
	return nil
}

// TestAlert sends a test to everyone who gets alerts.
func (s *Server) TestAlert() error {
	o, err := s.store.Options()
	if err != nil {
		return err
	}
	if o.AlertWebhook == "" && len(o.AlertExtensions) == 0 {
		return errors.New("enter a webhook or an extension first")
	}
	return s.sendAlert(o, trunkAlert{Event: "test", Since: time.Now(), Text: "This is a test alert from the PBX."})
}

// Guard counts failed logins of phones and of the web UI.
func (s *Server) Guard() *guard.Guard { return s.guard }

// ApplyOptions makes settings changed in the store take effect.
func (s *Server) ApplyOptions() error {
	o, err := s.store.Options()
	if err != nil {
		return err
	}
	s.guard.SetLimits(guard.Limits{
		Failures: o.GuardFailures,
		Window:   time.Duration(o.GuardMinutes) * time.Minute,
		Block:    time.Duration(o.GuardBlockMinutes) * time.Minute,
		Never:    o.GuardNever,
	})
	return nil
}

// housekeeping runs until ctx is done.
func (s *Server) housekeeping(ctx context.Context) {
	for {
		s.expireRecordings()
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}
