package app

import (
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/omi-ai-alternative-source-code/internal/platform"
)

var sources = map[string]string{"typed": "Typed", "pasted": "Pasted text", "microphone": "Browser microphone", "browser": "Browser speech recognition", "upload": "Uploaded recording", "device": "Device", "api": "API"}

func clock(ms int64) string {
	t := max(0, ms/1000)
	if t >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", t/3600, t/60%60, t%60)
	}
	return fmt.Sprintf("%d:%02d", t/60, t%60)
}

// lines loads the transcript for a page or an answer.
func (s *service) transcript(t Row, after int64) ([]Row, error) {
	rs, err := s.a.DB.All("SELECT s.id,s.kind,s.way,s.speaker,s.text,s.said_ms,s.edited,COALESCE(p.name,'') AS name FROM sentences s LEFT JOIN speakers p ON p.talk_id=s.talk_id AND p.label=s.speaker WHERE s.talk_id=? AND s.id>? ORDER BY s.said_ms,s.id", t.I("id"), after)
	last := int64(0)
	for _, r := range rs {
		r["who"], r["clock"] = nameOr(r.S("name"), r.I("speaker")), clock(r.I("said_ms")-t.I("started_ms"))
		r["fresh"] = r.I("speaker") != last
		last = r.I("speaker")
		delete(r, "name")
	}
	return rs, err
}

// decorate adds what lists show about conversations.
func (s *service) decorate(uid int64, ts []Row) []Row {
	z := s.zone(uid)
	for _, t := range ts {
		at := time.UnixMilli(t.I("started_ms")).In(z)
		t["day"], t["at"], t["long"] = at.Format("Mon 2 January"), at.Format("15:04"), clock(t.I("ended_ms")-t.I("started_ms"))
		t["from"] = sources[t.S("source")]
		ps, _ := s.a.DB.All("SELECT label,name FROM speakers WHERE talk_id=? ORDER BY label LIMIT 6", t.I("id"))
		who := []string{}
		for _, p := range ps {
			who = append(who, nameOr(p.S("name"), p.I("label")))
		}
		t["people"] = strings.Join(who, ", ")
		if t.S("title") == "" {
			t["title"] = "New conversation"
		}
	}
	return ts
}

const listed = "SELECT t.*,(SELECT COUNT(*) FROM findings f WHERE f.talk_id=t.id AND f.status='offered') AS offers,(SELECT COUNT(*) FROM findings f WHERE f.talk_id=t.id AND f.status IN('kept','done')) AS kept FROM talks t WHERE t.workspace_id=? AND t.user_id=? "

func (s *service) listen(c *ctx) (string, Row, error) {
	open, err := s.a.DB.All(listed+"AND t.state<>'closed' ORDER BY t.id DESC", c.WSID(), c.UID())
	if err != nil {
		return "", nil, err
	}
	recent, err := s.a.DB.All(listed+"AND t.state='closed' ORDER BY t.started_ms DESC LIMIT 6", c.WSID(), c.UID())
	if err != nil {
		return "", nil, err
	}
	tasks, err := s.a.DB.All("SELECT * FROM findings WHERE workspace_id=? AND user_id=? AND kind='task' AND status='kept' ORDER BY due='',due,id LIMIT 6", c.WSID(), c.UID())
	if err != nil {
		return "", nil, err
	}
	as, err := s.a.DB.All("SELECT id,name,language,text FROM announcements WHERE workspace_id=? ORDER BY id LIMIT 30", c.WSID())
	if err != nil {
		return "", nil, err
	}
	p, h := s.prefs(c.WSID(), c.UID()), s.house(c.WSID())
	return "listen", Row{"Title": "Listen", "Open": s.decorate(c.UID(), open), "Recent": s.decorate(c.UID(), recent), "Tasks": s.dues(c.UID(), tasks), "Announcements": as, "Prefs": p, "MaxDays": h.I("sound_days"), "Ears": s.ears(c.WSID()) != nil, "Me": first(c.User.S("name")), "Offers": s.a.DB.Int("SELECT COUNT(*) FROM findings WHERE workspace_id=? AND user_id=? AND status='offered'", c.WSID(), c.UID())}, nil
}

// dues writes days the way people say them.
func (s *service) dues(uid int64, rs []Row) []Row {
	today := time.Now().In(s.zone(uid)).Format("2006-01-02")
	for _, r := range rs {
		if d, err := time.Parse("2006-01-02", r.S("due")); err == nil {
			r["day"], r["late"] = d.Format("Mon 2 Jan"), r.S("due") < today && r.S("status") != "done"
			if r.S("due") == today {
				r["day"] = "Today"
			}
		}
	}
	return rs
}

// mark shows where a search hit is. The text is escaped before the marks are added.
func mark(s string) template.HTML {
	return template.HTML(strings.NewReplacer("\x01", "<mark>", "\x02", "</mark>").Replace(template.HTMLEscapeString(s)))
}

// ask turns typed words into a safe full-text query.
func ask(q string) string {
	out := []string{}
	for _, w := range strings.Fields(clean(q, 200)) {
		if w = strings.ReplaceAll(w, `"`, ""); w != "" {
			out = append(out, `"`+w+`"`)
		}
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, " ") + "*"
}

func (s *service) search(ws, uid int64, q string, limit int) ([]Row, error) {
	if q = ask(q); q == "" {
		return nil, nil
	}
	rs, err := s.a.DB.All(`SELECT x.*,t.title,t.started_ms FROM (
		SELECT s.talk_id,s.id AS sentence_id,'sentence' AS kind,highlight(found,0,char(1),char(2)) AS hit,s.text AS text,s.said_ms,COALESCE(p.name,'') AS name,s.speaker,rank AS r FROM found JOIN sentences s ON found.rowid=s.id*2 JOIN talks t ON t.id=s.talk_id AND t.workspace_id=?1 AND t.user_id=?2 LEFT JOIN speakers p ON p.talk_id=s.talk_id AND p.label=s.speaker WHERE found MATCH ?3
		UNION ALL SELECT f.talk_id,f.sentence_id,f.kind,highlight(found,0,char(1),char(2)),f.text,0,'',0,rank FROM found JOIN findings f ON found.rowid=f.id*2+1 AND f.workspace_id=?1 AND f.user_id=?2 WHERE found MATCH ?3
		) x JOIN talks t ON t.id=x.talk_id ORDER BY x.r LIMIT ?4`, ws, uid, q, limit)
	for _, r := range rs {
		r["html"] = mark(r.S("hit"))
		delete(r, "hit")
		delete(r, "r")
		if r.S("kind") == "sentence" {
			r["who"], r["clock"] = nameOr(r.S("name"), r.I("speaker")), clock(r.I("said_ms")-r.I("started_ms"))
		}
		r["day"] = time.UnixMilli(r.I("started_ms")).In(s.zone(uid)).Format("2 Jan 2006")
	}
	return rs, err
}

// decide applies the person's choice to a task or memory.
func (s *service) decide(f Row, do, text, due string) error {
	id, status := f.I("id"), f.S("status")
	if text = clean(text, 300); text == "" {
		text = f.S("text")
	}
	if due != "" {
		if _, err := time.Parse("2006-01-02", due); err != nil {
			return platform.UserError("Choose a valid day.")
		}
	}
	switch do {
	case "keep", "save":
		if do == "keep" || status == "offered" {
			status = "kept"
		}
	case "done", "open":
		if f.S("kind") != "task" || status == "offered" {
			return platform.UserError("Keep the task first.")
		}
		text, due, status = f.S("text"), f.S("due"), map[string]string{"done": "done", "open": "kept"}[do]
	case "drop":
		status = ""
	default:
		return platform.UserError("Choose what to do.")
	}
	if f.S("kind") == "memory" {
		due = ""
	}
	tx, err := s.a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("DELETE FROM found WHERE rowid=?1*2+1", id); err != nil {
		return err
	}
	if status == "" {
		links, err := s.a.DB.All("SELECT DISTINCT link_id FROM deliveries WHERE finding_id=? AND status IN('sent','sending')", id)
		if err != nil {
			return err
		}
		for _, l := range links {
			if err := forgetNote(tx, l.I("link_id"), f.I("talk_id"), gone{items: []int64{id}}); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("DELETE FROM findings WHERE id=?", id); err != nil {
			return err
		}
		s.wipe.Store(true)
		return tx.Commit()
	}
	if _, err := tx.Exec("UPDATE findings SET text=?,due=?,status=?,decided_at=? WHERE id=?", text, due, status, platform.Now(), id); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO found(rowid,text) VALUES(?,?)", id*2+1, text); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.queue(f.I("workspace_id"), f.I("user_id"), f.S("kind"), f.I("talk_id"), 0, id)
	return nil
}

func back(c *ctx, fallback string) string {
	if b := c.F("back"); strings.HasPrefix(b, "/app") && !strings.ContainsAny(b, "\\\r\n") {
		return b
	}
	return fallback
}

func (s *service) pages() {
	a := s.a
	a.Member("GET /app/now", "viewer", func(c *ctx) error {
		rs, err := a.DB.All("SELECT t.id,t.state,t.source,COALESCE(d.name,'') AS device FROM talks t LEFT JOIN devices d ON d.id=t.device_id WHERE t.workspace_id=? AND t.user_id=? AND t.state<>'closed' ORDER BY t.id DESC", c.WSID(), c.UID())
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"open": rs})
	})
	a.Member("POST /app/talks", "viewer", func(c *ctx) error {
		way := c.F("way")
		if !slices.Contains([]string{"typed", "microphone", "browser", "upload"}, way) {
			return platform.UserError("Choose how the conversation comes in.")
		}
		if (way == "microphone" || way == "upload") && s.ears(c.WSID()) == nil {
			return errNoEar
		}
		r := Row{"source": way, "action": "button in the browser", "keep_days": int64(0)}
		if c.F("told") == "1" {
			r["told_at"] = platform.Now()
			if id, _ := strconv.ParseInt(c.F("announcement"), 10, 64); id > 0 {
				if n, err := a.Record("announcements", c.WSID(), id); err == nil {
					r["announcement"] = n.S("text")
				}
			}
		}
		if c.F("keep") == "1" && (way == "microphone" || way == "upload") {
			d, _ := strconv.ParseInt(c.F("days"), 10, 64)
			r["keep_days"] = max(1, d)
		}
		if t := clean(c.F("title"), 120); t != "" {
			r["title"], r["own_title"] = t, 1
		}
		id, err := s.start(c.WSID(), c.UID(), r, names(c.F("people")))
		if err != nil {
			return err
		}
		if c.F("answer") == "json" {
			return c.JSON(201, Row{"talk": id})
		}
		return c.Go(fmt.Sprintf("/app/talks/%d", id), "")
	})
	a.Member("POST /app/paste", "viewer", func(c *ctx) error {
		id, err := s.paste(c.WSID(), c.UID(), c.F("title"), c.F("text"), "pasted", c.F("agreed") == "1")
		return thenGo(c, err, fmt.Sprintf("/app/talks/%d", id), "")
	})
	a.Member("POST /app/upload", "viewer", func(c *ctx) error {
		f, h, err := c.R.FormFile("file")
		if err != nil {
			return platform.UserError("Choose a WAV file with up to 5 MB.")
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, maxUpload+1))
		if err != nil {
			return err
		}
		if len(b) > maxUpload {
			return platform.UserError("The file is larger than 5 MB.")
		}
		k, err := readWAV(b)
		if err != nil {
			return err
		}
		days, _ := strconv.ParseInt(c.F("days"), 10, 64)
		if c.F("keep") != "1" {
			days = 0
		}
		id, err := s.upload(c.WSID(), c.UID(), clean(strings.TrimSuffix(h.Filename, ".wav"), 120), k, days)
		return thenGo(c, err, fmt.Sprintf("/app/talks/%d", id), "The recording is being turned into text.")
	})
	a.Member("GET /app/talks", "viewer", func(c *ctx) error {
		pg, _ := strconv.Atoi(c.F("page"))
		pg = max(1, pg)
		rs, err := a.DB.All(listed+"ORDER BY t.started_ms DESC LIMIT 31 OFFSET ?", c.WSID(), c.UID(), (pg-1)*30)
		if err != nil {
			return err
		}
		more := len(rs) > 30
		s.decorate(c.UID(), rs[:min(30, len(rs))])
		return c.Render("talks", Row{"Title": "Conversations", "Rows": rs[:min(30, len(rs))], "Page": pg, "Next": pg + 1, "Prev": pg - 1, "More": more})
	})
	a.Member("GET /app/search", "viewer", func(c *ctx) error {
		rs, err := s.search(c.WSID(), c.UID(), c.F("q"), 60)
		if err != nil {
			return err
		}
		return c.Render("search", Row{"Title": "Search", "Q": c.F("q"), "Rows": rs})
	})
	for kind, title := range map[string]string{"task": "Tasks", "memory": "Memories"} {
		a.Member("GET /app/"+map[string]string{"task": "tasks", "memory": "memories"}[kind], "viewer", func(c *ctx) error {
			q := "SELECT f.*,t.title AS talk FROM findings f JOIN talks t ON t.id=f.talk_id WHERE f.workspace_id=? AND f.user_id=? AND f.kind=? AND f.status=? ORDER BY "
			offered, err := a.DB.All(q+"f.id DESC LIMIT 100", c.WSID(), c.UID(), kind, "offered")
			if err != nil {
				return err
			}
			kept, err := a.DB.All(q+"f.due='',f.due,f.id DESC LIMIT 500", c.WSID(), c.UID(), kind, "kept")
			if err != nil {
				return err
			}
			done, err := a.DB.All(q+"f.decided_at DESC LIMIT 50", c.WSID(), c.UID(), kind, "done")
			if err != nil {
				return err
			}
			return c.Render("findings", Row{"Title": title, "Kind": kind, "Offered": s.dues(c.UID(), offered), "Kept": s.dues(c.UID(), kept), "Done": s.dues(c.UID(), done)})
		})
	}
	a.Member("POST /app/findings/{id}", "viewer", func(c *ctx) error {
		f, err := a.DB.One("SELECT * FROM findings WHERE id=? AND workspace_id=? AND user_id=? AND kind IN('task','memory')", c.ID("id"), c.WSID(), c.UID())
		if err != nil || f == nil {
			return orMissing(err)
		}
		due := c.F("due")
		if !c.R.Form.Has("due") {
			due = f.S("due")
		}
		return thenGo(c, s.decide(f, c.F("do"), c.F("text"), due), back(c, fmt.Sprintf("/app/talks/%d", f.I("talk_id"))), "")
	})
	page := func(pattern string, h func(c *ctx, t Row) error) {
		a.Member(pattern, "viewer", func(c *ctx) error {
			t, err := s.talk(c, c.ID("id"))
			if err != nil {
				return err
			}
			return h(c, t)
		})
	}
	page("GET /app/talks/{id}", s.show)
	page("GET /app/talks/{id}/since", func(c *ctx, t Row) error {
		after, _ := strconv.ParseInt(c.F("after"), 10, 64)
		rs, err := s.transcript(t, after)
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"state": t.S("state"), "sentences": rs})
	})
	page("POST /app/talks/{id}/say", func(c *ctx, t Row) error {
		js := func(c *ctx) error {
			if err := takes(t); err != nil {
				return err
			}
			way := "typed"
			if c.F("way") == "browser" && t.S("source") == "browser" {
				way = "browser"
			}
			sp, _ := strconv.ParseInt(c.F("speaker"), 10, 64)
			text := clean(c.F("text"), 8000)
			if text == "" {
				return platform.UserError("Write what was said.")
			}
			now := nowMS()
			from := now
			if v, _ := strconv.ParseInt(c.F("ms"), 10, 64); way == "browser" && v > 0 {
				from = max(t.I("started_ms"), now-min(v, 60_000))
			}
			if way == "browser" {
				list, _ := s.spellings(c.WSID())
				text = correct(text, list)
			}
			ids, err := s.add(t, spread(text, way, sp, from, now))
			if err != nil {
				return err
			}
			if c.F("answer") == "json" {
				return c.JSON(200, Row{"state": "live", "sentences": s.sentencesOf(ids)})
			}
			return c.Go(fmt.Sprintf("/app/talks/%d", t.I("id")), "")
		}
		if c.F("answer") == "json" {
			return api(js)(c)
		}
		return js(c)
	})
	page("POST /app/talks/{id}/audio", func(c *ctx, t Row) error {
		return api(func(c *ctx) error {
			if t.S("source") != "microphone" && t.S("source") != "upload" {
				return platform.UserError("This conversation does not take sound.")
			}
			if err := takes(t); err != nil {
				return err
			}
			k, err := sound(c)
			if err != nil {
				return err
			}
			from := nowMS() - k.ms()
			if t.S("source") == "upload" {
				at, _ := strconv.ParseInt(c.R.URL.Query().Get("at"), 10, 64)
				from = t.I("started_ms") + 1 + max(0, min(at, 24*3600_000))
			}
			sp, _ := strconv.ParseInt(c.R.URL.Query().Get("speaker"), 10, 64)
			ids, err := s.record(c.R.Context(), t, k, sp, from, t.S("source"))
			if err != nil {
				return err
			}
			return c.JSON(200, Row{"state": "live", "sentences": s.sentencesOf(ids)})
		})(c)
	})
	for word, state := range map[string]string{"pause": "paused", "resume": "live", "end": "closed"} {
		page("POST /app/talks/{id}/"+word, func(c *ctx, t Row) error {
			if err := s.turn(t, state); err != nil {
				return err
			}
			if word == "end" && a.DB.Int("SELECT COUNT(*) FROM talks WHERE id=?", t.I("id")) == 0 {
				return c.Go("/app", "Nothing was said, so nothing was stored.")
			}
			return c.Go(fmt.Sprintf("/app/talks/%d", t.I("id")), "")
		})
	}
	here := func(t Row) string { return fmt.Sprintf("/app/talks/%d", t.I("id")) }
	page("POST /app/talks/{id}/forget", func(c *ctx, t Row) error {
		n, err := s.forget(t)
		if err != nil {
			return err
		}
		return c.Go(here(t), fmt.Sprintf("The last five minutes are gone: %d sentences.", n))
	})
	page("POST /app/talks/{id}/delete", func(c *ctx, t Row) error {
		return thenGo(c, s.remove(t), "/app/talks", "The conversation and everything from it is deleted.")
	})
	page("POST /app/talks/{id}/agreed", func(c *ctx, t Row) error {
		if t.I("agreed_at") > 0 {
			_, err := a.DB.Run("UPDATE talks SET agreed_at=0 WHERE id=?", t.I("id"))
			return thenGo(c, err, here(t), "The mark is removed. Extensions that need it get nothing more from this conversation.")
		}
		_, err := a.DB.Run("UPDATE talks SET agreed_at=? WHERE id=?", platform.Now(), t.I("id"))
		if err == nil {
			s.queueClosed(t.I("id"))
		}
		return thenGo(c, err, here(t), "Marked: everyone agreed.")
	})
	page("POST /app/talks/{id}/title", func(c *ctx, t Row) error {
		n := clean(c.F("title"), 120)
		if n == "" {
			return platform.UserError("Enter a title.")
		}
		_, err := a.DB.Run("UPDATE talks SET title=?,own_title=1 WHERE id=?", n, t.I("id"))
		return thenGo(c, err, here(t), "Renamed.")
	})
	page("POST /app/talks/{id}/card", func(c *ctx, t Row) error {
		n, err := a.DB.Changed("UPDATE talks SET card='waiting' WHERE id=? AND state='closed' AND card='ready'", t.I("id"))
		if err == nil && n == 0 {
			err = platform.UserError("The card is being prepared already.")
		}
		return thenGo(c, err, here(t), "")
	})
	page("POST /app/talks/{id}/speakers", func(c *ctx, t Row) error {
		label, _ := strconv.ParseInt(c.F("label"), 10, 64)
		if label == 0 {
			label = a.DB.Int("SELECT COALESCE(MAX(label),0)+1 FROM speakers WHERE talk_id=?", t.I("id"))
		}
		if label < 1 || label > 20 {
			return platform.UserError("Up to 20 speakers are possible.")
		}
		_, err := a.DB.Run("INSERT INTO speakers(talk_id,label,name) VALUES(?,?,?) ON CONFLICT(talk_id,label) DO UPDATE SET name=excluded.name", t.I("id"), label, clean(c.F("name"), 60))
		s.changed(c.UID(), t.I("id"), "names")
		if c.F("answer") == "json" && err == nil {
			return c.JSON(200, Row{"label": label})
		}
		return thenGo(c, err, here(t), "")
	})
	page("POST /app/talks/{id}/sentences/{sid}", func(c *ctx, t Row) error {
		r, err := a.DB.One("SELECT * FROM sentences WHERE id=? AND talk_id=?", c.ID("sid"), t.I("id"))
		if err != nil || r == nil {
			return orMissing(err)
		}
		if c.F("do") == "remove" {
			_, err := s.drop(t, "s.id=?", r.I("id"))
			if err == nil && a.DB.Int("SELECT COUNT(*) FROM sentences WHERE talk_id=?", t.I("id")) == 0 && t.S("state") == "closed" {
				return thenGo(c, s.remove(t), "/app/talks", "That was the last sentence, so the conversation is deleted.")
			}
			return thenGo(c, err, here(t), "The sentence and everything from it is deleted.")
		}
		text, sp := clean(c.F("text"), maxSentence), r.I("speaker")
		if v, _ := strconv.ParseInt(c.F("speaker"), 10, 64); v > 0 && a.DB.Int("SELECT COUNT(*) FROM speakers WHERE talk_id=? AND label=?", t.I("id"), v) > 0 {
			sp = v
		}
		if text == "" || r.S("kind") != "said" {
			return platform.UserError("Write what was said, or delete the sentence.")
		}
		tx, err := a.DB.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		for _, q := range []struct {
			q string
			v []any
		}{{"UPDATE sentences SET edited=CASE WHEN text<>?1 THEN 1 ELSE edited END,text=?1,speaker=?2 WHERE id=?3", []any{text, sp, r.I("id")}}, {"DELETE FROM found WHERE rowid=?", []any{r.I("id") * 2}}, {"INSERT INTO found(rowid,text) VALUES(?,?)", []any{r.I("id") * 2, text}}} {
			if _, err := tx.Exec(q.q, q.v...); err != nil {
				return err
			}
		}
		s.wipe.Store(true)
		return thenGo(c, tx.Commit(), fmt.Sprintf("%s#s%d", here(t), r.I("id")), "Saved.")
	})
	page("GET /app/talks/{id}/export/{kind}", func(c *ctx, t Row) error {
		kind := c.R.PathValue("kind")
		var out, mime string
		switch kind {
		case "txt", "md":
			text, err := s.asText(t, kind == "md")
			if err != nil {
				return err
			}
			out, mime = text, map[string]string{"txt": "text/plain; charset=utf-8", "md": "text/markdown; charset=utf-8"}[kind]
		case "json":
			r, err := s.asData(t)
			if err != nil {
				return err
			}
			b, err := json.MarshalIndent(r, "", "  ")
			if err != nil {
				return err
			}
			out, mime = string(b), "application/json"
		default:
			return platform.ErrNotFound
		}
		c.W.Header().Set("Content-Type", mime)
		c.W.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="conversation-%d.%s"`, t.I("id"), kind))
		_, err := c.W.Write([]byte(out))
		return err
	})
	page("GET /app/talks/{id}/sound/{sid}", func(c *ctx, t Row) error {
		r, err := a.DB.One("SELECT * FROM sounds WHERE id=? AND talk_id=? AND expires_at>?", c.ID("sid"), t.I("id"), platform.Now())
		if err != nil || r == nil {
			return orMissing(err)
		}
		b, err := s.play(r)
		if err != nil {
			return err
		}
		c.W.Header().Set("Content-Type", "audio/wav")
		c.W.Header().Set("Cache-Control", "no-store")
		http.ServeContent(c.W, c.R, "", time.Time{}, strings.NewReader(b))
		return nil
	})
	s.restRoutes()
}

// upload stores a checked recording as a conversation and works through it in the background.
func (s *service) upload(ws, uid int64, title string, k clip, days int64) (int64, error) {
	if s.ears(ws) == nil {
		return 0, errNoEar
	}
	if k.ms() > 10*60_000 {
		return 0, platform.UserError("The recording is longer than 10 minutes.")
	}
	id, err := s.start(ws, uid, Row{"source": "upload", "title": title, "own_title": title != "", "keep_days": days}, nil)
	if err != nil {
		return 0, err
	}
	t, err := s.a.DB.One("SELECT * FROM talks WHERE id=?", id)
	if err != nil {
		return 0, err
	}
	t["started_ms"] = t.I("started_ms") + 1
	go s.intake(t, k)
	return id, nil
}

func (s *service) show(c *ctx, t Row) error {
	rs, err := s.transcript(t, 0)
	if err != nil {
		return err
	}
	fs, err := s.a.DB.All("SELECT f.*,s.said_ms FROM findings f JOIN sentences s ON s.id=f.sentence_id WHERE f.talk_id=? ORDER BY s.said_ms,f.id", t.I("id"))
	if err != nil {
		return err
	}
	points, tasks, mems, used := []Row{}, []Row{}, []Row{}, map[int64]string{}
	for _, f := range s.dues(c.UID(), fs) {
		f["clock"] = clock(f.I("said_ms") - t.I("started_ms"))
		if o, ok := strings.CutPrefix(f.S("origin"), "ext:"); ok {
			f["ext"] = o
		}
		switch f.S("kind") {
		case "point":
			points = append(points, f)
		case "task":
			tasks = append(tasks, f)
			used[f.I("sentence_id")] = "task"
		default:
			mems = append(mems, f)
			if used[f.I("sentence_id")] == "" {
				used[f.I("sentence_id")] = "memory"
			}
		}
	}
	for _, r := range rs {
		r["used"] = used[r.I("id")]
	}
	ps, err := s.a.DB.All("SELECT p.label,p.name,(SELECT COUNT(*) FROM sentences WHERE talk_id=p.talk_id AND speaker=p.label AND kind='said') AS n FROM speakers p WHERE talk_id=? ORDER BY label", t.I("id"))
	if err != nil {
		return err
	}
	if len(ps) == 0 {
		ps = []Row{{"label": int64(1), "name": "", "n": int64(0)}}
	}
	for _, p := range ps {
		p["who"] = nameOr(p.S("name"), p.I("label"))
	}
	snd, err := s.a.DB.All("SELECT id,ms,said_ms,expires_at FROM sounds WHERE talk_id=? AND expires_at>? ORDER BY said_ms", t.I("id"), platform.Now())
	if err != nil {
		return err
	}
	for _, r := range snd {
		r["clock"] = clock(r.I("said_ms") - t.I("started_ms"))
	}
	t["running"] = nowMS() - t.I("started_ms")
	s.decorate(c.UID(), []Row{t})
	dev, _ := s.a.DB.One("SELECT name FROM devices WHERE id=? AND user_id=?", t.I("device_id"), c.UID())
	return c.Render("talk", Row{"Title": t.S("title"), "T": t, "Lines": rs, "Points": points, "Tasks": tasks, "Memories": mems, "People": ps, "Sounds": snd, "Device": dev.S("name"), "Silence": s.prefs(c.WSID(), c.UID()).I("silence"), "Ears": s.ears(c.WSID()) != nil})
}
