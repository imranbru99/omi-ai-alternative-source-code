package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/omi-ai-alternative-source-code/internal/platform"
)

// api answers a JSON request and maps errors to status codes. Unknown errors are written to the log by the caller's page handler.
func api(h func(c *ctx) error) func(c *ctx) error {
	return func(c *ctx) error {
		err := h(c)
		var ue platform.UserError
		var big *http.MaxBytesError
		code, text := 0, ""
		switch {
		case err == nil:
			return nil
		case errors.Is(err, platform.ErrNotFound):
			code, text = 404, "not found"
		case errors.As(err, &big):
			code, text = 413, "too large"
		case errors.As(err, &ue):
			code, text = 422, ue.Error()
			switch ue {
			case errPaused, errEnded:
				code = 409
			case errType:
				code = 415
			case errTooLong, errLarge:
				code = 413
			case errSlow:
				code = 408
			case errNoEar:
				code = 503
			}
			if strings.Contains(text, "Upgrade to continue") {
				code = 429
			}
		default:
			return err
		}
		return c.JSON(code, Row{"error": text})
	}
}

const (
	errLarge = platform.UserError("One piece of sound may have 2 MB.")
	errSlow  = platform.UserError("The sound arrived too slowly.")
)

// body reads one upload with a limit in size and time.
func body(c *ctx, limit int64, wait time.Duration) ([]byte, error) {
	rc := http.NewResponseController(c.W)
	_ = rc.SetReadDeadline(time.Now().Add(wait))
	b, err := io.ReadAll(io.LimitReader(c.R.Body, limit+1))
	switch {
	case err != nil:
		leave(rc)
		return nil, errSlow
	case int64(len(b)) > limit:
		leave(rc)
		return nil, errLarge
	}
	return b, rc.SetReadDeadline(time.Time{})
}

// leave answers before the whole request has arrived. The server reads the rest for a moment, so the time for it
// has to be limited, or a sender that stalls would never get the answer.
func leave(rc *http.ResponseController) {
	_ = rc.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
}

// sound reads and checks one piece of sound.
func sound(c *ctx) (clip, error) {
	rate, ch, err := format(c.R.Header.Get("Content-Type"))
	if err != nil {
		return clip{}, err
	}
	b, err := body(c, maxPiece, 45*time.Second)
	if err != nil {
		return clip{}, err
	}
	k := clip{b[:len(b)-len(b)%max(2, ch*2)], rate, ch}
	if rate == 0 {
		if k, err = readWAV(b); err != nil {
			return k, err
		}
	}
	if len(k.pcm) == 0 {
		return k, platform.UserError("The recording is empty.")
	}
	if k.ms() > maxLength {
		return k, errTooLong
	}
	return k, nil
}

// once reports whether piece n of a conversation is new, so that a device can repeat a request safely.
func (s *service) once(talk int64, n string) (bool, error) {
	if n == "" {
		return true, nil
	}
	v, err := strconv.ParseInt(n, 10, 64)
	if err != nil || v < 0 {
		return false, platform.UserError("n has to be a number.")
	}
	got, err := s.a.DB.Changed("INSERT OR IGNORE INTO pieces(talk_id,n) VALUES(?,?)", talk, v)
	return got > 0, err
}

func (s *service) sentencesOf(ids []int64) []Row {
	out := []Row{}
	for _, id := range ids {
		if r, _ := s.a.DB.One("SELECT id,speaker,text FROM sentences WHERE id=?", id); r != nil {
			out = append(out, r)
		}
	}
	return out
}

func (s *service) deviceRoutes() {
	a := s.a
	route := func(pattern string, h func(c *ctx, d Row) error) {
		a.Public(pattern, func(c *ctx) error {
			key, _ := strings.CutPrefix(c.R.Header.Get("Authorization"), "Bearer ")
			d, err := a.DB.One("SELECT d.* FROM devices d JOIN members m ON m.workspace_id=d.workspace_id AND m.user_id=d.user_id JOIN users u ON u.id=d.user_id AND u.status='active' JOIN workspaces w ON w.id=d.workspace_id AND w.status='active' WHERE d.hash=?", platform.Hash(key))
			if err != nil {
				return err
			}
			if d == nil || key == "" {
				return c.JSON(401, Row{"error": "unknown device key"})
			}
			if !a.Allow("device:"+d.S("id"), 240, time.Minute) {
				return c.JSON(429, Row{"error": "240 requests a minute are possible"})
			}
			_, _ = a.DB.Run("UPDATE devices SET last_seen=? WHERE id=?", platform.Now(), d.I("id"))
			return api(func(c *ctx) error { return h(c, d) })(c)
		})
	}
	talk := func(c *ctx, d Row) (Row, error) {
		t, err := a.DB.One("SELECT * FROM talks WHERE id=? AND device_id=? AND user_id=? AND workspace_id=?", c.ID("id"), d.I("id"), d.I("user_id"), d.I("workspace_id"))
		if err == nil && t == nil {
			err = platform.ErrNotFound
		}
		return t, err
	}
	route("POST /device/v1/talks", func(c *ctx, d Row) error {
		var in struct {
			Told   bool
			Action string
			People []string
		}
		if json.NewDecoder(io.LimitReader(c.R.Body, 64<<10)).Decode(&in) != nil {
			return platform.UserError("Send a JSON object.")
		}
		in.Action = clean(in.Action, 40)
		if !in.Told {
			return platform.UserError("Set told to true after the people around were told about the recording.")
		}
		if in.Action == "" {
			return platform.UserError("Name the visible action that started the recording, for example \"button\".")
		}
		id, err := s.start(d.I("workspace_id"), d.I("user_id"), Row{"source": "device", "device_id": d.I("id"), "action": in.Action, "told_at": platform.Now(), "keep_days": s.prefs(d.I("workspace_id"), d.I("user_id")).I("sound_days")}, names(strings.Join(in.People, "\n")))
		if err != nil {
			return err
		}
		a.Notify(d.I("user_id"), d.S("name")+" is recording", fmt.Sprintf("/app/talks/%d", id))
		return c.JSON(201, Row{"talk": id, "state": "live"})
	})
	route("GET /device/v1/talks/{id}", func(c *ctx, d Row) error {
		t, err := talk(c, d)
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"talk": t.I("id"), "state": t.S("state"), "everyone_agreed": t.I("agreed_at") > 0})
	})
	route("POST /device/v1/talks/{id}/text", func(c *ctx, d Row) error {
		t, err := talk(c, d)
		if err != nil {
			return err
		}
		var in struct {
			Text    string
			N       json.Number
			Speaker int64
		}
		if json.NewDecoder(io.LimitReader(c.R.Body, 64<<10)).Decode(&in) != nil || strings.TrimSpace(in.Text) == "" {
			return platform.UserError("Send a JSON object with text.")
		}
		if err := takes(t); err != nil {
			return err
		}
		fresh, err := s.once(t.I("id"), in.N.String())
		if err != nil || !fresh {
			return firstOf(err, func() error { return c.JSON(200, Row{"state": "live", "repeated": true, "sentences": []Row{}}) })
		}
		now := nowMS()
		ids, err := s.add(t, spread(clean(in.Text, 8000), "device", in.Speaker, now, now))
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"state": "live", "sentences": s.sentencesOf(ids)})
	})
	route("POST /device/v1/talks/{id}/audio", func(c *ctx, d Row) error {
		t, err := talk(c, d)
		if err != nil {
			return err
		}
		if err := takes(t); err != nil {
			return err
		}
		k, err := sound(c)
		if err != nil {
			return err
		}
		fresh, err := s.once(t.I("id"), c.R.URL.Query().Get("n"))
		if err != nil || !fresh {
			return firstOf(err, func() error { return c.JSON(200, Row{"state": "live", "repeated": true, "sentences": []Row{}}) })
		}
		ids := []int64{}
		if loudness(k.pcm) >= quiet/4 {
			sp, _ := strconv.ParseInt(c.R.URL.Query().Get("speaker"), 10, 64)
			if ids, err = s.record(c.R.Context(), t, k, sp, nowMS()-k.ms(), "device"); err != nil {
				return err
			}
		}
		return c.JSON(200, Row{"state": "live", "sentences": s.sentencesOf(ids)})
	})
	route("POST /device/v1/talks/{id}/stream", func(c *ctx, d Row) error {
		t, err := talk(c, d)
		if err != nil {
			return err
		}
		return s.stream(c, t)
	})
	for word, state := range map[string]string{"pause": "paused", "resume": "live", "end": "closed"} {
		route("POST /device/v1/talks/{id}/"+word, func(c *ctx, d Row) error {
			t, err := talk(c, d)
			if err != nil {
				return err
			}
			if err := s.turn(t, state); err != nil {
				return err
			}
			return c.JSON(200, Row{"state": state})
		})
	}
	route("POST /device/v1/talks/{id}/forget", func(c *ctx, d Row) error {
		t, err := talk(c, d)
		if err != nil {
			return err
		}
		n, err := s.forget(t)
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"state": t.S("state"), "removed": n})
	})
}

func firstOf(err error, fn func() error) error {
	if err != nil {
		return err
	}
	return fn()
}

// stream reads raw samples from one long request and turns them into sentences while they arrive.
func (s *service) stream(c *ctx, t Row) error {
	rate, ch, err := format(c.R.Header.Get("Content-Type"))
	if err != nil {
		return err
	}
	if rate == 0 {
		return platform.UserError("A stream has to be audio/pcm with rate and channels. Send WAV files to /audio.")
	}
	if err := takes(t); err != nil {
		return err
	}
	if s.ears(t.I("workspace_id")) == nil {
		return errNoEar
	}
	rc, begin, count := http.NewResponseController(c.W), nowMS(), 0
	cut, buf := cutter{rate: rate, ch: ch}, make([]byte, 16<<10)
	one := func(k clip, from int64, loud bool) error {
		if !loud {
			return nil
		}
		ids, err := s.record(c.R.Context(), t, k, 1, begin+from, "device")
		count += len(ids)
		return err
	}
	check, broke, whole := time.Now(), error(nil), false
	defer func() {
		if !whole {
			leave(rc)
		}
	}()
	for {
		_ = rc.SetReadDeadline(time.Now().Add(20 * time.Second))
		n, err := c.R.Body.Read(buf)
		if n > 0 {
			if e := cut.feed(buf[:n], one); e != nil {
				return e
			}
		}
		if err != nil {
			if whole = err == io.EOF; !whole {
				broke = err
			}
			break
		}
		if time.Since(check) > 700*time.Millisecond {
			check = time.Now()
			now, err := s.a.DB.One("SELECT state,forgot_ms FROM talks WHERE id=?", t.I("id"))
			if err != nil {
				return err
			}
			if now == nil {
				return errEnded
			}
			if err := takes(now); err != nil { // somebody paused or ended it in the panel
				return err
			}
			if now.I("forgot_ms") > begin+cut.done {
				cut.done += (clip{cut.buf, rate, ch}).ms()
				cut.buf, cut.still = nil, 0
			}
		}
	}
	if whole {
		_ = rc.SetReadDeadline(time.Time{})
	}
	if err := cut.flush(one); err != nil && broke == nil {
		return err
	}
	if broke != nil {
		return errSlow
	}
	return c.JSON(200, Row{"state": "live", "sentences": count})
}

// turn pauses, continues or ends a conversation.
func (s *service) turn(t Row, state string) error {
	id := t.I("id")
	switch state {
	case "closed":
		if t.S("state") == "closed" {
			return nil
		}
		return s.end(t)
	case "paused":
		n, err := s.a.DB.Changed("UPDATE talks SET state='paused',paused_ms=? WHERE id=? AND state='live'", nowMS(), id)
		if err == nil && n == 0 && t.S("state") == "closed" {
			err = errEnded
		}
		s.changed(t.I("user_id"), id, "state")
		return err
	}
	n, err := s.a.DB.Changed("UPDATE talks SET state='live',seen_ms=? WHERE id=? AND state<>'closed'", nowMS(), id)
	if err == nil && n == 0 {
		err = errEnded
	}
	s.changed(t.I("user_id"), id, "state")
	return err
}
