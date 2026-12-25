package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/omi-ai-alternative-source-code/internal/agent"
	"github.com/imranbru99/omi-ai-alternative-source-code/internal/platform"
)

// permission is one thing that a connected program may receive or do.
type permission struct{ Key, Label, Detail string }

var permissions = []permission{
	{"sentences", "Every sentence, live", "The words, the speaker's name and the time, while people are still speaking"},
	{"transcript", "The finished transcript", "All sentences, once a conversation has ended"},
	{"summary", "Title and summary", "No transcript, no tasks"},
	{"tasks", "Tasks you keep", "The task and its day only, not the sentence it came from"},
	{"memories", "Memories you keep", "The text you agreed to, not the sentence it came from"},
	{"suggest", "Suggest tasks and memories", "Suggestions wait for your decision like all others"},
}

var retryAfter = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour}

func wanted(r Row) []string {
	out := []string{}
	for _, p := range permissions {
		if p.Key != "suggest" && r.B(p.Key) {
			out = append(out, p.Key)
		}
	}
	return out
}

func (s *service) checkAddress(a string) error {
	u, err := url.Parse(a)
	if err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" {
		return platform.UserError("Enter a complete web address without a user name.")
	}
	if u.Scheme == "http" && !s.a.Cfg.AllowPrivateNet {
		return platform.UserError("The address must start with https://, because conversations are private.")
	}
	return nil
}

// queue plans a message for every connected program that may receive this event. No text is copied: it is read when the message leaves.
func (s *service) queue(ws, uid int64, event string, talk, sentence, finding int64) {
	need := map[string]string{"sentence": "sentences", "transcript": "transcript", "summary": "summary", "task": "tasks", "memory": "memories"}[event]
	null := func(n int64) any {
		if n == 0 {
			return nil
		}
		return n
	}
	_, err := s.a.DB.Run("INSERT OR IGNORE INTO deliveries(link_id,event,talk_id,sentence_id,finding_id,created_at) SELECT l.id,?1,t.id,?2,?3,?4 FROM links l JOIN talks t ON t.id=?5 WHERE l.workspace_id=?6 AND l.user_id=?7 AND l.active=1 AND (','||l.wants||',') LIKE ?8 AND (l.only_agreed=0 OR t.agreed_at>0) AND t.created_at>=l.created_at", event, null(sentence), null(finding), platform.Now(), talk, ws, uid, "%,"+need+",%")
	if err != nil {
		slog.Error("queue", "err", err)
	}
}

// queueClosed plans what a finished conversation offers. Nothing is planned twice.
func (s *service) queueClosed(talk int64) {
	t, err := s.a.DB.One("SELECT * FROM talks WHERE id=? AND state='closed' AND card='ready'", talk)
	if err != nil || t == nil {
		return
	}
	ws, uid := t.I("workspace_id"), t.I("user_id")
	s.queue(ws, uid, "summary", talk, 0, 0)
	s.queue(ws, uid, "transcript", talk, 0, 0)
	fs, _ := s.a.DB.All("SELECT id,kind FROM findings WHERE talk_id=? AND status IN('kept','done') AND kind IN('task','memory')", talk)
	for _, f := range fs {
		s.queue(ws, uid, f.S("kind"), talk, 0, f.I("id"))
	}
}

// gone lists what a person deleted. An empty value stands for the whole conversation.
type gone struct{ sentences, items []int64 }

// forgetNote asks a program that received something to delete it as well. It carries numbers only.
func forgetNote(tx *sql.Tx, link, talk int64, g gone) error {
	in := Row{"conversation": talk, "all": len(g.sentences)+len(g.items) == 0}
	if len(g.sentences) > 0 {
		in["sentences"] = g.sentences
	}
	if len(g.items) > 0 {
		in["items"] = g.items // ids of tasks and memories
	}
	info, err := json.Marshal(in)
	if err == nil {
		_, err = tx.Exec("INSERT INTO deliveries(link_id,event,info,created_at) VALUES(?,'forget',?,?)", link, string(info), platform.Now())
	}
	return err
}

// deliver sends what is due. Each program is served by one goroutine, in order.
func (s *service) deliver() {
	rs, err := s.a.DB.All("SELECT DISTINCT link_id FROM deliveries WHERE status='waiting' AND next_at<=? LIMIT 50", platform.Now())
	if err != nil {
		slog.Error("deliveries", "err", err)
	}
	for _, r := range rs {
		link := r.I("link_id")
		if _, taken := s.busy.LoadOrStore(link, true); taken {
			continue
		}
		go func() {
			defer s.busy.Delete(link)
			defer func() {
				if v := recover(); v != nil {
					slog.Error("delivery", "value", v)
				}
			}()
			for s.bg.Err() == nil {
				d, err := s.a.DB.One("UPDATE deliveries SET status='sending',tries=tries+1 WHERE id=(SELECT id FROM deliveries WHERE link_id=? AND status='waiting' AND next_at<=? ORDER BY id LIMIT 1) RETURNING *", link, platform.Now())
				if err != nil || d == nil {
					if err != nil {
						slog.Error("delivery", "err", err)
					}
					return
				}
				s.post(d)
			}
		}()
	}
}

func (s *service) finish(d Row, status string, code int, note string) {
	_, err := s.a.DB.Run("UPDATE deliveries SET status=?,code=?,note=?,done_at=? WHERE id=?", status, code, note, platform.Now(), d.I("id"))
	if err != nil {
		slog.Error("delivery", "err", err)
	}
}

// post sends one message and decides what happens next.
func (s *service) post(d Row) {
	l, err := s.a.DB.One("SELECT l.* FROM links l JOIN members m ON m.workspace_id=l.workspace_id AND m.user_id=l.user_id JOIN users u ON u.id=l.user_id AND u.status='active' JOIN workspaces w ON w.id=l.workspace_id AND w.status='active' WHERE l.id=? AND l.active=1", d.I("link_id"))
	if err != nil || l == nil {
		s.finish(d, "stopped", 0, "The connection is paused.")
		return
	}
	body, why, err := s.compose(l, d)
	if err != nil {
		slog.Error("message", "err", err)
		why = "The message could not be prepared."
	}
	if why != "" {
		s.finish(d, "stopped", 0, why)
		return
	}
	code, answer, err := s.call(l, d.I("id"), body)
	switch {
	case err == nil && code >= 200 && code < 300:
		s.finish(d, "sent", code, "")
		if slices.Contains(strings.Split(l.S("wants"), ","), "suggest") && d.I("talk_id") > 0 {
			s.suggestions(l, d, answer)
		}
	case code == http.StatusGone:
		s.finish(d, "failed", code, "The program no longer wants messages, so the connection was paused.")
		_, _ = s.a.DB.Run("UPDATE links SET active=0 WHERE id=?", l.I("id"))
		s.a.Notify(l.I("user_id"), "An extension stopped accepting messages", fmt.Sprintf("/app/extensions/%d", l.I("id")))
	default:
		note := fmt.Sprintf("Answered with status %d.", code)
		if err != nil {
			note = reason(err)
		}
		if n := d.I("tries"); n <= int64(len(retryAfter)) && d.S("event") != "test" {
			_, err := s.a.DB.Run("UPDATE deliveries SET status='waiting',code=?,note=?,next_at=? WHERE id=?", code, note, time.Now().Add(retryAfter[n-1]).Unix(), d.I("id"))
			if err != nil {
				slog.Error("delivery", "err", err)
			}
			return
		}
		s.finish(d, "failed", code, note)
		if d.S("event") != "test" {
			s.a.Notify(l.I("user_id"), "An extension could not be reached", fmt.Sprintf("/app/extensions/%d", l.I("id")))
		}
	}
}

// compose writes the body from what is stored now. The second value explains why nothing is sent.
func (s *service) compose(l, d Row) ([]byte, string, error) {
	out := Row{"id": d.I("id"), "event": d.S("event"), "sent_at": platform.Now()}
	switch d.S("event") {
	case "test":
		out["message"] = "This is a test. It contains nothing from your conversations."
	case "forget":
		var in Row
		if err := json.Unmarshal([]byte(d.S("info")), &in); err != nil {
			return nil, "", err
		}
		out["forget"] = in
	default:
		t, err := s.a.DB.One("SELECT * FROM talks WHERE id=?", d.I("talk_id"))
		if err != nil || t == nil {
			return nil, "The conversation was deleted.", err
		}
		if l.B("only_agreed") && t.I("agreed_at") == 0 {
			return nil, "Not everyone agreed to this conversation.", nil
		}
		talk := Row{"id": t.I("id"), "started_at": t.I("started_ms") / 1000, "everyone_agreed": t.I("agreed_at") > 0}
		out["conversation"] = talk
		const q = "SELECT s.id,s.text,s.said_ms,s.speaker,COALESCE(p.name,'') AS name FROM sentences s LEFT JOIN speakers p ON p.talk_id=s.talk_id AND p.label=s.speaker WHERE s.kind='said' AND "
		form := func(r Row) Row {
			return Row{"id": r.I("id"), "speaker": nameOr(r.S("name"), r.I("speaker")), "text": r.S("text"), "at": float64(r.I("said_ms")-t.I("started_ms")) / 1000}
		}
		switch d.S("event") {
		case "sentence":
			r, err := s.a.DB.One(q+"s.id=?", d.I("sentence_id"))
			if err != nil || r == nil {
				return nil, "The sentence was deleted.", err
			}
			out["sentence"] = form(r)
		case "transcript":
			rs, err := s.a.DB.All(q+"s.talk_id=? ORDER BY s.said_ms,s.id", t.I("id"))
			if err != nil {
				return nil, "", err
			}
			all := []Row{}
			for _, r := range rs {
				all = append(all, form(r))
			}
			out["sentences"] = all
		case "summary":
			rs, err := s.a.DB.All("SELECT text FROM findings WHERE talk_id=? AND kind='point' ORDER BY id", t.I("id"))
			if err != nil {
				return nil, "", err
			}
			ps := []string{}
			for _, r := range rs {
				ps = append(ps, r.S("text"))
			}
			talk["title"], talk["minutes"], out["summary"] = t.S("title"), (t.I("ended_ms")-t.I("started_ms")+59_999)/60_000, ps
		case "task", "memory":
			f, err := s.a.DB.One("SELECT * FROM findings WHERE id=? AND status IN('kept','done')", d.I("finding_id"))
			if err != nil || f == nil {
				return nil, "It is no longer kept.", err
			}
			x := Row{"id": f.I("id"), "text": f.S("text")}
			if d.S("event") == "task" {
				x["due"], x["done"] = f.S("due"), f.S("status") == "done"
			}
			out[d.S("event")] = x
		}
	}
	b, err := json.Marshal(out)
	return b, "", err
}

// call sends signed JSON. The headers follow the Standard Webhooks format, so existing libraries can check them.
func (s *service) call(l Row, id int64, body []byte) (int, []byte, error) {
	x, cancel := context.WithTimeout(s.bg, 15*time.Second)
	defer cancel()
	rq, err := http.NewRequestWithContext(x, "POST", l.S("address"), bytes.NewReader(body))
	if err != nil {
		return 0, nil, platform.UserError("The address is not valid.")
	}
	mid, ts := fmt.Sprintf("msg_%d", id), strconv.FormatInt(time.Now().Unix(), 10)
	rq.Header.Set("Content-Type", "application/json")
	rq.Header.Set("User-Agent", "Aforesaid/1")
	rq.Header.Set("Webhook-Id", mid)
	rq.Header.Set("Webhook-Timestamp", ts)
	rq.Header.Set("Webhook-Signature", sign(s.a.Open(l.S("secret")), mid, ts, body))
	cl := agent.Client(s.a.Cfg.AllowPrivateNet, 15*time.Second)
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse } // private text never follows a redirect
	defer cl.CloseIdleConnections()
	rs, err := cl.Do(rq)
	if err != nil {
		return 0, nil, err
	}
	defer rs.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(rs.Body, 64<<10))
	return rs.StatusCode, b, nil
}

func newSecret() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return "whsec_" + base64.StdEncoding.EncodeToString(b)
}

func sign(secret, id, ts string, body []byte) string {
	k, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	m := hmac.New(sha256.New, k)
	m.Write([]byte(id + "." + ts + "."))
	m.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// suggestions reads what a program offers. Everything waits for the person's decision.
func (s *service) suggestions(l, d Row, answer []byte) {
	var in struct {
		Offer []struct{ Kind, Text, Due string }
	}
	if json.Unmarshal(answer, &in) != nil || len(in.Offer) == 0 {
		return
	}
	sentence := d.I("sentence_id")
	if sentence == 0 {
		sentence = s.a.DB.Int("SELECT id FROM sentences WHERE talk_id=? AND kind='said' ORDER BY said_ms DESC,id DESC LIMIT 1", d.I("talk_id"))
	}
	for _, o := range in.Offer[:min(len(in.Offer), 5)] {
		text := clean(o.Text, 300)
		if o.Kind != "task" && o.Kind != "memory" || text == "" || private.MatchString(text) {
			continue
		}
		if _, err := time.Parse("2006-01-02", o.Due); err != nil || o.Kind == "memory" {
			o.Due = ""
		}
		// the conversation may be gone by now, then nothing is stored
		_, err := s.a.DB.Run("INSERT INTO findings(talk_id,sentence_id,workspace_id,user_id,kind,text,due,status,origin,created_at) SELECT t.id,s.id,t.workspace_id,t.user_id,?1,?2,?3,'offered',?4,?5 FROM talks t JOIN sentences s ON s.talk_id=t.id WHERE t.id=?6 AND s.id=?7 AND (SELECT COUNT(*) FROM findings WHERE talk_id=t.id)<200", o.Kind, text, o.Due, "ext:"+l.S("name"), platform.Now(), d.I("talk_id"), sentence)
		if err != nil {
			slog.Error("suggestion", "err", err)
		}
	}
	s.changed(l.I("user_id"), d.I("talk_id"), "offer")
}

func nameOr(name string, label int64) string {
	if name != "" {
		return name
	}
	return fmt.Sprintf("Speaker %d", label)
}

func (s *service) link(c *ctx) (Row, error) {
	r, err := s.a.DB.One("SELECT * FROM links WHERE id=? AND workspace_id=? AND user_id=?", c.ID("id"), c.WSID(), c.UID())
	if err == nil && r == nil {
		err = platform.ErrNotFound
	}
	return r, err
}

func (s *service) showEntry(c *ctx, r Row) error {
	r["wants"] = strings.Join(wanted(r), ",")
	if r.B("suggest") {
		r["wants"] = r.S("wants") + ",suggest"
	}
	return c.Render("entry", Row{"Title": r.S("name"), "Rec": r, "Perms": allowed(r.S("wants")), "Write": c.Can("manager"), "Host": host(r.S("address"))})
}

func host(a string) string {
	if u, err := url.Parse(a); err == nil {
		return u.Host
	}
	return ""
}

func allowed(wants string) []permission {
	out, w := []permission{}, strings.Split(wants, ",")
	for _, p := range permissions {
		if slices.Contains(w, p.Key) {
			out = append(out, p)
		}
	}
	return out
}

func (s *service) linkPages() {
	a := s.a
	a.Member("GET /app/extensions", "viewer", func(c *ctx) error {
		ls, err := a.DB.All("SELECT l.*,(SELECT COUNT(*) FROM deliveries WHERE link_id=l.id AND status='sent') AS sent,(SELECT COUNT(*) FROM deliveries WHERE link_id=l.id AND status='waiting') AS waiting,(SELECT status FROM deliveries WHERE link_id=l.id AND status<>'waiting' ORDER BY id DESC LIMIT 1) AS last FROM links l WHERE workspace_id=? AND user_id=? ORDER BY id DESC", c.WSID(), c.UID())
		if err != nil {
			return err
		}
		for _, l := range ls {
			l["perms"], l["host"] = allowed(l.S("wants")), host(l.S("address"))
		}
		cs, err := a.DB.All("SELECT * FROM catalogue WHERE workspace_id=? AND status='active' ORDER BY name", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("extensions", Row{"Title": "Extensions", "Links": ls, "Entries": cs, "Perms": permissions, "Own": c.Can("editor")})
	})
	a.Member("POST /app/extensions", "viewer", func(c *ctx) error {
		name, address, limit := clean(c.F("name"), 60), c.F("address"), ""
		for _, p := range permissions {
			limit += p.Key + ","
		}
		if e := c.F("entry"); e != "" {
			id, _ := strconv.ParseInt(e, 10, 64)
			r, err := a.Record("catalogue", c.WSID(), id)
			if err != nil {
				return err
			}
			if r.S("status") != "active" {
				return platform.UserError("This extension is not offered at the moment.")
			}
			name, address, limit = r.S("name"), r.S("address"), strings.Join(wanted(r), ",")
			if r.B("suggest") {
				limit += ",suggest"
			}
		} else if !c.Can("editor") {
			return platform.ErrForbidden
		}
		_ = c.R.ParseForm()
		wants, reads := []string{}, false
		for _, p := range allowed(limit) {
			if slices.Contains(c.R.Form["wants"], p.Key) {
				wants, reads = append(wants, p.Key), reads || p.Key != "suggest"
			}
		}
		if name == "" || !reads {
			return platform.UserError("Add a name and choose at least one thing that it receives.")
		}
		if err := s.checkAddress(address); err != nil {
			return err
		}
		if a.DB.Int("SELECT COUNT(*) FROM links WHERE workspace_id=? AND user_id=?", c.WSID(), c.UID()) >= 20 {
			return platform.UserError("20 extensions are connected already.")
		}
		secret := newSecret()
		id, err := a.DB.Insert("links", Row{"workspace_id": c.WSID(), "user_id": c.UID(), "name": name, "address": address, "wants": strings.Join(wants, ","), "secret": a.Seal(secret), "only_agreed": c.F("everyone") != "all", "created_at": platform.Now()})
		if err != nil {
			return err
		}
		c.Audit("extension.connect", host(address))
		return s.linkPage(c, id, secret)
	})
	a.Member("GET /app/extensions/{id}", "viewer", func(c *ctx) error {
		return s.linkPage(c, c.ID("id"), "")
	})
	do := func(name string, fn func(c *ctx, l Row) error) {
		a.Member("POST /app/extensions/{id}/"+name, "viewer", func(c *ctx) error {
			l, err := s.link(c)
			if err != nil {
				return err
			}
			return fn(c, l)
		})
	}
	do("test", func(c *ctx, l Row) error {
		if !l.B("active") {
			return platform.UserError("Switch the extension on first.")
		}
		if !a.Allow(fmt.Sprintf("test:%d", l.I("id")), 10, time.Minute) {
			return platform.UserError("Wait a minute before the next test.")
		}
		id, err := a.DB.Insert("deliveries", Row{"link_id": l.I("id"), "event": "test", "status": "sending", "tries": 1, "created_at": platform.Now()})
		if err != nil {
			return err
		}
		d, err := a.DB.One("SELECT * FROM deliveries WHERE id=?", id)
		if err != nil {
			return err
		}
		s.post(d)
		d, err = a.DB.One("SELECT * FROM deliveries WHERE id=?", id)
		if err != nil {
			return err
		}
		back := fmt.Sprintf("/app/extensions/%d", l.I("id"))
		if d.S("status") == "sent" {
			return c.Go(back, fmt.Sprintf("The extension answered with status %d.", d.I("code")))
		}
		return c.Fail(back, "The test failed. "+d.S("note"))
	})
	do("switch", func(c *ctx, l Row) error {
		_, err := a.DB.Run("UPDATE links SET active=1-active WHERE id=?", l.I("id"))
		if err != nil {
			return err
		}
		if l.B("active") {
			_, err = a.DB.Run("UPDATE deliveries SET status='stopped',note='You paused the connection.',done_at=? WHERE link_id=? AND status='waiting'", platform.Now(), l.I("id"))
		}
		return thenGo(c, err, fmt.Sprintf("/app/extensions/%d", l.I("id")), map[bool]string{true: "Paused. Nothing is sent.", false: "Switched on."}[l.B("active")])
	})
	do("secret", func(c *ctx, l Row) error {
		secret := newSecret()
		if _, err := a.DB.Run("UPDATE links SET secret=? WHERE id=?", a.Seal(secret), l.I("id")); err != nil {
			return err
		}
		return s.linkPage(c, l.I("id"), secret)
	})
	do("remove", func(c *ctx, l Row) error {
		_, err := a.DB.Run("DELETE FROM links WHERE id=?", l.I("id"))
		c.Audit("extension.remove", host(l.S("address")))
		return thenGo(c, err, "/app/extensions", "The extension is disconnected.")
	})
	a.Member("POST /app/deliveries/{id}/again", "viewer", func(c *ctx) error {
		d, err := a.DB.One("SELECT d.* FROM deliveries d JOIN links l ON l.id=d.link_id WHERE d.id=? AND l.workspace_id=? AND l.user_id=?", c.ID("id"), c.WSID(), c.UID())
		if err != nil || d == nil {
			return orMissing(err)
		}
		n, err := a.DB.Changed("UPDATE deliveries SET status='waiting',tries=0,next_at=0,note='' WHERE id=? AND status IN('failed','stopped') AND event<>'test'", d.I("id"))
		if err == nil && n == 0 {
			err = platform.UserError("Only failed messages can be sent again.")
		}
		return thenGo(c, err, fmt.Sprintf("/app/extensions/%d", d.I("link_id")), "It is sent again.")
	})
}

func thenGo(c *ctx, err error, to, msg string) error {
	if err != nil {
		return err
	}
	return c.Go(to, msg)
}

func orMissing(err error) error {
	if err != nil {
		return err
	}
	return platform.ErrNotFound
}

func (s *service) linkPage(c *ctx, id int64, secret string) error {
	l, err := s.a.DB.One("SELECT * FROM links WHERE id=? AND workspace_id=? AND user_id=?", id, c.WSID(), c.UID())
	if err != nil || l == nil {
		return orMissing(err)
	}
	ds, err := s.a.DB.All("SELECT d.*,t.title AS talk FROM deliveries d LEFT JOIN talks t ON t.id=d.talk_id WHERE d.link_id=? ORDER BY d.id DESC LIMIT 60", id)
	if err != nil {
		return err
	}
	return c.Render("extension", Row{"Title": l.S("name"), "Link": l, "Host": host(l.S("address")), "Perms": allowed(l.S("wants")), "Log": ds, "Secret": secret})
}
