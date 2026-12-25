package app

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/omi-ai-alternative-source-code/internal/platform"
)

// play returns a kept piece of sound.
func (s *service) play(r Row) (string, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, filepath.Base(r.S("file"))))
	if err != nil {
		return "", err
	}
	if k := s.a.Open(string(b)); k != "" {
		return k, nil
	}
	return "", errors.New("sound file cannot be opened with this secret key")
}

// asText writes a conversation for people.
func (s *service) asText(t Row, md bool) (string, error) {
	d, err := s.asData(t)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	head, item := "", "- "
	if md {
		head = "## "
		b.WriteString("# ")
	}
	at := time.UnixMilli(t.I("started_ms")).In(s.zone(t.I("user_id")))
	agreed := "not marked as agreed"
	if t.I("agreed_at") > 0 {
		agreed = "everyone agreed"
	}
	fmt.Fprintf(&b, "%s\n\n%s, %s\n", t.S("title"), at.Format("Monday 2 January 2006, 15:04"), agreed)
	for _, p := range [][2]string{{"summary", "Summary"}, {"tasks", "Tasks"}, {"memories", "Worth remembering"}} {
		fs := d[p[0]].([]Row)
		if len(fs) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n%s%s\n\n", head, p[1])
		for _, f := range fs {
			extra := ""
			if f.S("due") != "" {
				extra = " (" + f.S("due") + ")"
			}
			if f.S("status") == "offered" {
				extra += " [not decided]"
			}
			b.WriteString(item + f.S("text") + extra + "\n")
		}
	}
	fmt.Fprintf(&b, "\n%sTranscript\n\n", head)
	for _, r := range d["sentences"].([]Row) {
		if md {
			fmt.Fprintf(&b, "**%s** (%s): %s\n\n", r.S("speaker"), r.S("clock"), r.S("text"))
		} else {
			fmt.Fprintf(&b, "[%s] %s: %s\n", r.S("clock"), r.S("speaker"), r.S("text"))
		}
	}
	return b.String(), nil
}

// asData returns a conversation with everything that belongs to it.
func (s *service) asData(t Row) (Row, error) {
	rs, err := s.transcript(t, 0)
	if err != nil {
		return nil, err
	}
	ss := []Row{}
	for _, r := range rs {
		ss = append(ss, Row{"id": r.I("id"), "at": float64(r.I("said_ms")-t.I("started_ms")) / 1000, "clock": r.S("clock"), "speaker": r.S("who"), "text": r.S("text"), "kind": r.S("kind"), "source": r.S("way")})
	}
	out := Row{"id": t.I("id"), "title": t.S("title"), "state": t.S("state"), "source": t.S("source"), "started_at": t.I("started_ms") / 1000, "ended_at": t.I("ended_ms") / 1000, "everyone_agreed": t.I("agreed_at") > 0, "announcement": t.S("announcement"), "card": t.S("card"), "sentences": ss}
	for _, k := range [][2]string{{"summary", "point"}, {"tasks", "task"}, {"memories", "memory"}} {
		fs, err := s.a.DB.All("SELECT id,sentence_id,text,due,status FROM findings WHERE talk_id=? AND kind=? ORDER BY id", t.I("id"), k[1])
		if err != nil {
			return nil, err
		}
		out[k[0]] = fs
	}
	return out, nil
}

var langCode = regexp.MustCompile(`^[a-z]{2,3}(-[A-Z]{2})?$`)

func (s *service) minePages() {
	a := s.a
	a.Member("GET /app/mine", "viewer", func(c *ctx) error {
		n := func(q string) int64 { return a.DB.Int(q, c.WSID(), c.UID()) }
		return c.Render("mine", Row{"Title": "My data", "Prefs": s.prefs(c.WSID(), c.UID()), "MaxDays": s.house(c.WSID()).I("sound_days"), "Model": s.model(c.WS).Ready(), "ModelName": s.model(c.WS).Name, "ModelHost": host(s.model(c.WS).Base),
			"Talks": n("SELECT COUNT(*) FROM talks WHERE workspace_id=? AND user_id=?"), "Sentences": n("SELECT COUNT(*) FROM sentences s JOIN talks t ON t.id=s.talk_id WHERE t.workspace_id=? AND t.user_id=?"), "Kept": n("SELECT COUNT(*) FROM findings WHERE workspace_id=? AND user_id=? AND status IN('kept','done')"), "Sounds": n("SELECT COUNT(*) FROM sounds s JOIN talks t ON t.id=s.talk_id WHERE t.workspace_id=? AND t.user_id=?"), "Seconds": n("SELECT SUM(s.ms)/1000 FROM sounds s JOIN talks t ON t.id=s.talk_id WHERE t.workspace_id=? AND t.user_id=?")})
	})
	a.Member("POST /app/mine", "viewer", func(c *ctx) error {
		num := func(k string, lo, hi int64) (int64, error) {
			v, err := strconv.ParseInt(c.F(k), 10, 64)
			if err != nil || v < lo || v > hi {
				return 0, platform.UserError(fmt.Sprintf("Enter a number from %d to %d.", lo, hi))
			}
			return v, nil
		}
		silence, e1 := num("silence", 1, 60)
		sound, e2 := num("sound_days", 0, s.house(c.WSID()).I("sound_days"))
		text, e3 := num("text_days", 0, 3650)
		if err := errors.Join(e1, e2, e3); err != nil {
			for _, e := range []error{e1, e2, e3} {
				if e != nil {
					return e
				}
			}
		}
		_, err := a.DB.Run("INSERT INTO prefs(workspace_id,user_id,silence,sound_days,text_days,use_model) VALUES(?,?,?,?,?,?) ON CONFLICT(workspace_id,user_id) DO UPDATE SET silence=excluded.silence,sound_days=excluded.sound_days,text_days=excluded.text_days,use_model=excluded.use_model", c.WSID(), c.UID(), silence, sound, text, c.F("use_model") == "1")
		return thenGo(c, err, "/app/mine", "Saved.")
	})
	a.Member("GET /app/mine/export.zip", "viewer", func(c *ctx) error {
		if !a.Allow(fmt.Sprintf("export:%d", c.UID()), 6, time.Minute) {
			return platform.UserError("Wait a minute before the next export.")
		}
		ts, err := a.DB.All("SELECT * FROM talks WHERE workspace_id=? AND user_id=? ORDER BY id", c.WSID(), c.UID())
		if err != nil {
			return err
		}
		links, err := a.DB.All("SELECT id,name,address,wants,only_agreed,active,created_at FROM links WHERE workspace_id=? AND user_id=?", c.WSID(), c.UID())
		if err != nil {
			return err
		}
		devs, err := a.DB.All("SELECT id,name,last_seen,created_at FROM devices WHERE workspace_id=? AND user_id=?", c.WSID(), c.UID())
		if err != nil {
			return err
		}
		log, err := a.DB.All("SELECT d.id,d.link_id,d.event,d.talk_id,d.status,d.code,d.note,d.created_at,d.done_at FROM deliveries d JOIN links l ON l.id=d.link_id WHERE l.workspace_id=? AND l.user_id=? ORDER BY d.id", c.WSID(), c.UID())
		if err != nil {
			return err
		}
		c.W.Header().Set("Content-Type", "application/zip")
		c.W.Header().Set("Content-Disposition", `attachment; filename="aforesaid-export.zip"`)
		z := zip.NewWriter(c.W)
		put := func(name string, b []byte) error {
			w, err := z.Create(name)
			if err == nil {
				_, err = w.Write(b)
			}
			return err
		}
		all := []Row{}
		for _, t := range ts {
			d, err := s.asData(t)
			if err != nil {
				return err
			}
			all = append(all, d)
			text, err := s.asText(t, true)
			if err == nil {
				err = put(fmt.Sprintf("conversations/%d.md", t.I("id")), []byte(text))
			}
			if err != nil {
				return err
			}
			fs, err := a.DB.All("SELECT * FROM sounds WHERE talk_id=? ORDER BY said_ms", t.I("id"))
			if err != nil {
				return err
			}
			for i, f := range fs {
				b, err := s.play(f)
				if err == nil {
					err = put(fmt.Sprintf("sound/%d-%03d.wav", t.I("id"), i+1), []byte(b))
				}
				if err != nil && !os.IsNotExist(err) {
					return err
				}
			}
		}
		b, err := json.MarshalIndent(Row{"exported_at": platform.Now(), "conversations": all, "extensions": links, "devices": devs, "deliveries": log, "preferences": s.prefs(c.WSID(), c.UID())}, "", "  ")
		if err == nil {
			err = put("data.json", b)
		}
		if err == nil {
			err = z.Close()
		}
		return err
	})
	a.Member("POST /app/mine/delete", "viewer", func(c *ctx) error {
		if strings.ToLower(c.F("word")) != "delete" {
			return platform.UserError("Type the word delete to confirm.")
		}
		if err := s.removeAll(c.WSID(), c.UID()); err != nil {
			return err
		}
		c.Audit("mine.delete", "")
		return c.Go("/app/mine", "Everything of yours in this workspace is deleted.")
	})
	a.Member("GET /app/devices", "viewer", func(c *ctx) error { return s.devicePage(c, "") })
	a.Member("POST /app/devices", "viewer", func(c *ctx) error {
		n := clean(c.F("name"), 60)
		if n == "" {
			return platform.UserError("Name the device.")
		}
		if a.DB.Int("SELECT COUNT(*) FROM devices WHERE workspace_id=? AND user_id=?", c.WSID(), c.UID()) >= 10 {
			return platform.UserError("10 devices are connected already.")
		}
		key := "dk_" + platform.Token(24)
		if _, err := a.DB.Insert("devices", Row{"workspace_id": c.WSID(), "user_id": c.UID(), "name": n, "hash": platform.Hash(key), "prefix": key[:9], "created_at": platform.Now()}); err != nil {
			return err
		}
		c.Audit("device.add", "")
		return s.devicePage(c, key)
	})
	a.Member("POST /app/devices/{id}/remove", "viewer", func(c *ctx) error {
		n, err := a.DB.Changed("DELETE FROM devices WHERE id=? AND workspace_id=? AND user_id=?", c.ID("id"), c.WSID(), c.UID())
		if err != nil || n == 0 {
			return orMissing(err)
		}
		return c.Go("/app/devices", "The device can no longer send anything.")
	})
	a.Member("GET /app/speech", "manager", func(c *ctx) error {
		h := s.house(c.WSID())
		return c.Render("speech", Row{"Title": "Speech service", "House": h, "HasKey": h.S("token") != "", "Shared": host(s.env.S("address")), "Private": a.Cfg.AllowPrivateNet, "Used": a.Used(c.WSID(), "minutes")})
	})
	a.Member("POST /app/speech", "manager", func(c *ctx) error {
		h := s.house(c.WSID())
		address, token := strings.TrimRight(c.F("address"), "/"), h.S("token")
		if address != "" {
			if err := s.checkAddress(address); err != nil {
				return err
			}
			if c.F("model") == "" {
				return platform.UserError("Enter the model name of the speech service.")
			}
		}
		if address != h.S("address") {
			token = "" // a stored key never travels to another host
		}
		if v := c.F("key"); v != "" {
			token = a.Seal(v)
		}
		if l := c.F("language"); l != "" && !langCode.MatchString(l) {
			return platform.UserError("Enter a language code such as en or de, or leave it empty.")
		}
		days, err := strconv.ParseInt(c.F("sound_days"), 10, 64)
		if err != nil || days < 0 || days > 365 {
			return platform.UserError("Sound may be kept from 0 to 365 days.")
		}
		_, err = a.DB.Run("INSERT INTO house(workspace_id,address,model,token,language,sound_days) VALUES(?,?,?,?,?,?) ON CONFLICT(workspace_id) DO UPDATE SET address=excluded.address,model=excluded.model,token=excluded.token,language=excluded.language,sound_days=excluded.sound_days", c.WSID(), address, clean(c.F("model"), 100), token, c.F("language"), days)
		if err == nil { // a shorter limit also applies to what is stored already
			_, err = a.DB.Run("UPDATE sounds SET expires_at=MIN(expires_at,created_at+?1*86400) WHERE talk_id IN(SELECT id FROM talks WHERE workspace_id=?2)", days, c.WSID())
		}
		if err == nil {
			_, err = a.DB.Run("UPDATE talks SET keep_days=MIN(keep_days,?) WHERE workspace_id=? AND state<>'closed'", days, c.WSID())
		}
		c.Audit("speech.settings", host(address))
		return thenGo(c, err, "/app/speech", "Saved.")
	})
	a.Member("POST /app/speech/test", "manager", func(c *ctx) error {
		ear := s.ears(c.WSID())
		if ear == nil {
			return errNoEar
		}
		if !a.Allow(fmt.Sprintf("ear:%d", c.WSID()), 6, time.Minute) {
			return platform.UserError("Wait a minute before the next test.")
		}
		begin := time.Now()
		text, err := s.hear(c.R.Context(), ear, tone(), "")
		if err != nil {
			return c.Fail("/app/speech", "The test failed. "+reason(err))
		}
		said := "It heard no words, which is right for a test tone."
		if text != "" {
			said = "It understood: " + platform.Trunc(80, text)
		}
		return c.Go("/app/speech", fmt.Sprintf("The service answered in %d ms. %s", time.Since(begin).Milliseconds(), said))
	})
}

func (s *service) devicePage(c *ctx, key string) error {
	ds, err := s.a.DB.All("SELECT *,(SELECT COUNT(*) FROM talks WHERE device_id=devices.id) AS talks FROM devices WHERE workspace_id=? AND user_id=? ORDER BY id DESC", c.WSID(), c.UID())
	if err != nil {
		return err
	}
	return c.Render("devices", Row{"Title": "Devices", "Rows": ds, "Key": key, "Base": s.a.Cfg.BaseURL, "Ears": s.ears(c.WSID()) != nil})
}

// restRoutes is the part of the API that belongs to the person who made the key.
func (s *service) restRoutes() {
	a := s.a
	one := func(c *ctx) (Row, error) { return s.talk(c, c.ID("id")) }
	brief := func(t Row) Row {
		return Row{"id": t.I("id"), "title": t.S("title"), "state": t.S("state"), "source": t.S("source"), "started_at": t.I("started_ms") / 1000, "everyone_agreed": t.I("agreed_at") > 0, "card": t.S("card")}
	}
	a.API("GET /api/v1/talks", "viewer", func(c *ctx) error {
		before, _ := strconv.ParseInt(c.F("before"), 10, 64)
		if before <= 0 {
			before = 1 << 60
		}
		rs, err := a.DB.All("SELECT * FROM talks WHERE workspace_id=? AND user_id=? AND id<? ORDER BY id DESC LIMIT 50", c.WSID(), c.UID(), before)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, t := range rs {
			out = append(out, brief(t))
		}
		return c.JSON(200, Row{"data": out})
	})
	a.API("POST /api/v1/talks", "editor", func(c *ctx) error {
		var in struct {
			Title, Text string
			Agreed      bool `json:"everyone_agreed"`
		}
		if json.NewDecoder(c.R.Body).Decode(&in) != nil {
			return platform.UserError("Send a JSON object.")
		}
		id, err := s.paste(c.WSID(), c.UID(), clean(in.Title, 120), in.Text, "api", in.Agreed)
		if err != nil {
			return err
		}
		return c.JSON(201, Row{"id": id, "card": "waiting"})
	})
	a.API("POST /api/v1/recordings", "editor", api(func(c *ctx) error {
		rate, ch, err := format(c.R.Header.Get("Content-Type"))
		if err != nil {
			return err
		}
		b, err := body(c, maxUpload, time.Minute)
		if err != nil {
			if err == errLarge {
				return c.JSON(413, Row{"error": "A recording may have 5 MB."})
			}
			return err
		}
		k := clip{b, rate, ch}
		if rate == 0 {
			if k, err = readWAV(b); err != nil {
				return err
			}
		}
		if len(k.pcm) < 2 {
			return platform.UserError("The recording is empty.")
		}
		id, err := s.upload(c.WSID(), c.UID(), clean(c.R.URL.Query().Get("title"), 120), k, 0)
		if err != nil {
			return err
		}
		return c.JSON(202, Row{"id": id, "state": "live"})
	}))
	a.API("GET /api/v1/talks/{id}", "viewer", func(c *ctx) error {
		t, err := one(c)
		if err != nil {
			return err
		}
		d, err := s.asData(t)
		if err != nil {
			return err
		}
		return c.JSON(200, d)
	})
	a.API("DELETE /api/v1/talks/{id}", "editor", func(c *ctx) error {
		t, err := one(c)
		if err == nil {
			err = s.remove(t)
		}
		if err == nil {
			c.W.WriteHeader(204)
		}
		return err
	})
	a.API("GET /api/v1/search", "viewer", func(c *ctx) error {
		rs, err := s.search(c.WSID(), c.UID(), c.F("q"), 50)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, r := range rs {
			out = append(out, Row{"kind": r.S("kind"), "text": r.S("text"), "talk": r.I("talk_id"), "sentence": r.I("sentence_id"), "title": r.S("title")})
		}
		return c.JSON(200, Row{"data": out})
	})
	for path, kind := range map[string]string{"tasks": "task", "memories": "memory"} {
		a.API("GET /api/v1/"+path, "viewer", func(c *ctx) error {
			rs, err := a.DB.All("SELECT id,text,due,status,talk_id AS talk,sentence_id AS sentence FROM findings WHERE workspace_id=? AND user_id=? AND kind=? AND status<>'offered' ORDER BY id DESC LIMIT 500", c.WSID(), c.UID(), kind)
			if err != nil {
				return err
			}
			return c.JSON(200, Row{"data": rs})
		})
	}
	a.API("PATCH /api/v1/tasks/{id}", "editor", func(c *ctx) error {
		var in struct{ Done bool }
		if json.NewDecoder(c.R.Body).Decode(&in) != nil {
			return platform.UserError("Send a JSON object.")
		}
		f, err := a.DB.One("SELECT * FROM findings WHERE id=? AND workspace_id=? AND user_id=? AND kind='task' AND status<>'offered'", c.ID("id"), c.WSID(), c.UID())
		if err != nil || f == nil {
			return orMissing(err)
		}
		if err := s.decide(f, map[bool]string{true: "done", false: "open"}[in.Done], "", ""); err != nil {
			return err
		}
		return c.JSON(200, Row{"id": f.I("id"), "done": in.Done})
	})
}
