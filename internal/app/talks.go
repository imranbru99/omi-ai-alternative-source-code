package app

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/imranbru99/omi-ai-alternative-source-code/internal/platform"
)

const (
	maxSentence  = 2000    // characters
	maxPaste     = 400_000 // characters, about 40 hours of slow talk or 6 hours of a busy meeting
	maxSentences = 20_000
	forgetSpan   = 5 * time.Minute
	pauseLimit   = time.Hour
)

// said is one sentence on its way into a conversation.
type said struct {
	kind, way, text string
	speaker         int64
	from, to        int64 // unix milliseconds
}

// talk loads a conversation of the person who asks.
func (s *service) talk(c *ctx, id int64) (Row, error) {
	r, err := s.a.DB.One("SELECT * FROM talks WHERE id=? AND workspace_id=? AND user_id=?", id, c.WSID(), c.UID())
	if err == nil && r == nil {
		err = platform.ErrNotFound
	}
	return r, err
}

func names(s string) []string {
	out := []string{}
	for _, n := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == ';' }) {
		if n = clean(n, 60); n != "" && len(out) < 20 && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// clean makes one line of text without control characters.
func clean(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	return platform.Trunc(n, strings.Join(strings.Fields(s), " "))
}

// start opens a conversation. Sound may only be recorded after the people in the room were told.
func (s *service) start(ws, uid int64, r Row, people []string) (int64, error) {
	recorded := r.S("source") == "microphone" || r.S("source") == "browser" || r.S("source") == "device"
	if recorded && r.I("told_at") == 0 {
		return 0, platform.UserError("Tell everyone first that you are going to record.")
	}
	if s.a.DB.Int("SELECT COUNT(*) FROM talks WHERE user_id=? AND workspace_id=? AND state<>'closed'", uid, ws) >= 5 {
		return 0, platform.UserError("Five conversations are open already. End one of them first.")
	}
	if err := s.a.Spend(ws, "talks", 1); err != nil {
		return 0, err
	}
	now := nowMS()
	r["workspace_id"], r["user_id"], r["created_at"] = ws, uid, platform.Now()
	for _, k := range []string{"started_ms", "seen_ms"} {
		if r.I(k) == 0 {
			r[k] = now
		}
	}
	r["keep_days"] = min(r.I("keep_days"), s.house(ws).I("sound_days"))
	id, err := s.a.DB.Insert("talks", r)
	if err != nil {
		return 0, err
	}
	for i, n := range people {
		if _, err := s.a.DB.Insert("speakers", Row{"talk_id": id, "label": i + 1, "name": n}); err != nil {
			return 0, err
		}
	}
	s.changed(uid, id, "state")
	return id, nil
}

// changed tells the open pages of one person that something happened. It carries no text.
func (s *service) changed(uid, talk int64, what string) {
	s.a.Hub.Publish(fmt.Sprintf("user:%d", uid), "talk", Row{"talk": talk, "what": what})
}

// add stores sentences. It checks in the same statement that the conversation still takes them:
// nothing may be written after a pause, or when it was spoken before the person said "forget".
func (s *service) add(t Row, items []said) ([]int64, error) {
	ids, id := []int64{}, t.I("id")
	if s.a.DB.Int("SELECT COUNT(*) FROM sentences WHERE talk_id=?", id)+int64(len(items)) > maxSentences {
		return nil, platform.UserError("This conversation is full. End it and start a new one.")
	}
	tx, err := s.a.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, x := range items {
		if x.text = clean(x.text, maxSentence); x.text == "" {
			continue
		}
		if x.kind == "" {
			x.kind = "said"
		}
		if x.speaker < 1 || x.speaker > 20 {
			x.speaker = 1
		}
		res, err := tx.Exec("INSERT INTO sentences(talk_id,kind,way,speaker,text,said_ms,until_ms,created_at) SELECT ?1,?2,?3,?4,?5,?6,?7,?8 WHERE EXISTS(SELECT 1 FROM talks WHERE id=?1 AND (state='live' OR state='paused' AND paused_ms>=?7) AND forgot_ms<?6)", id, x.kind, x.way, x.speaker, x.text, x.from, x.to, platform.Now())
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		sid, err := res.LastInsertId()
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO speakers(talk_id,label) VALUES(?,?)", id, x.speaker); err != nil {
			return nil, err
		}
		if x.kind == "said" {
			if _, err := tx.Exec("INSERT INTO found(rowid,text) VALUES(?,?)", sid*2, x.text); err != nil {
				return nil, err
			}
			ids = append(ids, sid)
		}
	}
	if _, err := tx.Exec("UPDATE talks SET seen_ms=MAX(seen_ms,?) WHERE id=?", nowMS(), id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, sid := range ids {
		s.queue(t.I("workspace_id"), t.I("user_id"), "sentence", id, sid, 0)
	}
	s.changed(t.I("user_id"), id, "sentence")
	return ids, nil
}

var (
	shorts   = map[string]bool{"mr": true, "mrs": true, "ms": true, "dr": true, "prof": true, "st": true, "no": false, "vs": true, "etc": false, "e.g": true, "i.e": true, "approx": true, "nr": true}
	stamped  = regexp.MustCompile(`^\s*[\[(]?(\d{1,2}):(\d{2})(?::(\d{2}))?(?:[.,]\d+)?[\])]?\s*[-–]?\s*`)
	speaking = regexp.MustCompile(`^\s*([\p{L}][\p{L}\p{N} .'’_-]{0,39}?)\s*(?:[\[(]\d{1,2}:\d{2}(?::\d{2})?[\])])?\s*:\s+(.+)$`)
)

// split cuts a text into sentences, so that every task can point to the exact one.
func split(text string) []string {
	r, out, from := []rune(text), []string{}, 0
	for i := 0; i < len(r); i++ {
		if !strings.ContainsRune(".!?…。！？", r[i]) {
			continue
		}
		wide := strings.ContainsRune("。！？", r[i])
		for i+1 < len(r) && strings.ContainsRune(".!?…”\"’')", r[i+1]) {
			i++
		}
		if !wide && i+1 < len(r) && !unicode.IsSpace(r[i+1]) {
			continue
		}
		if r[i] == '.' {
			j := i
			for j > from && !unicode.IsSpace(r[j-1]) {
				j--
			}
			if w := strings.ToLower(strings.TrimRight(string(r[j:i]), ".")); shorts[w] || len([]rune(w)) == 1 && !unicode.IsDigit(r[j]) && w != "i" {
				continue
			}
		}
		if t := strings.TrimSpace(string(r[from : i+1])); t != "" {
			out = append(out, t)
		}
		from = i + 1
	}
	if t := strings.TrimSpace(string(r[from:])); t != "" {
		out = append(out, t)
	}
	return out
}

// spread gives each sentence of one recorded piece its share of the time.
func spread(text, way string, speaker, from, to int64) []said {
	parts, total := split(text), 0
	for _, p := range parts {
		total += len(p)
	}
	out, at := []said{}, from
	for _, p := range parts {
		end := min(to, at+(to-from)*int64(len(p))/int64(max(1, total)))
		out = append(out, said{way: way, text: p, speaker: speaker, from: at, to: end})
		at = end
	}
	return out
}

// parse reads a pasted conversation. "Nora: text" names a speaker and "[00:12]" sets the time.
func parse(text string) (people []string, out []said, long time.Duration) {
	type line struct {
		who, text string
		at        int64
	}
	ls, count := []line{}, map[string]int{}
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		x := line{at: -1}
		if m := stamped.FindStringSubmatch(l); m != nil {
			a, _ := strconv.ParseInt(m[1], 10, 64)
			b, _ := strconv.ParseInt(m[2], 10, 64)
			if x.at = a*60 + b; m[3] != "" {
				d, _ := strconv.ParseInt(m[3], 10, 64)
				x.at = x.at*60 + d
			}
			l = l[len(m[0]):]
		}
		if m := speaking.FindStringSubmatch(l); m != nil && len(strings.Fields(m[1])) <= 4 {
			x.who, l = clean(m[1], 60), m[2]
			count[x.who]++
		}
		if x.text = strings.TrimSpace(l); x.text != "" {
			ls = append(ls, x)
		}
	}
	labelled := 0
	for _, n := range count {
		labelled += n
	}
	named := labelled*2 >= len(ls) && len(count) <= 20 // a single "Note: …" in running text is not a speaker
	at, zero, who := int64(0), int64(-1), int64(1)
	for _, l := range ls {
		if l.who != "" && named {
			i := slices.Index(people, l.who)
			if i < 0 {
				people, i = append(people, l.who), len(people)
			}
			who = int64(i + 1)
		} else if l.who != "" {
			l.text = l.who + ": " + l.text
		}
		if l.at >= 0 {
			if zero < 0 {
				zero = l.at
			}
			at = max(at, (l.at-zero)*1000)
		}
		for _, p := range split(l.text) {
			d := int64(len([]rune(p))) * 65 // reading speed, when no times are given
			out = append(out, said{way: "pasted", text: p, speaker: who, from: at, to: at + d})
			at += d
		}
	}
	return people, out, time.Duration(at) * time.Millisecond
}

// paste stores a finished conversation from text.
func (s *service) paste(ws, uid int64, title, text, source string, agreed bool) (int64, error) {
	if len([]rune(text)) > maxPaste {
		return 0, platform.UserError("The text is too long. 400,000 characters are possible at once.")
	}
	people, items, long := parse(text)
	if len(items) == 0 {
		return 0, platform.UserError("Paste a conversation first.")
	}
	if len(items) > maxSentences {
		return 0, platform.UserError("The text has too many sentences for one conversation.")
	}
	begin := time.Now().Add(-long).UnixMilli()
	r := Row{"source": source, "started_ms": begin, "title": clean(title, 120), "own_title": title != ""}
	if agreed {
		r["agreed_at"] = platform.Now()
	}
	id, err := s.start(ws, uid, r, people)
	if err != nil {
		return 0, err
	}
	for i := range items {
		items[i].from += begin
		items[i].to += begin
	}
	t := Row{"id": id, "workspace_id": ws, "user_id": uid}
	if _, err = s.add(t, items); err != nil {
		_ = s.remove(t)
		return 0, err
	}
	return id, s.end(t)
}

// end closes a conversation and asks for its card. An empty one is removed.
func (s *service) end(t Row) error {
	id, uid := t.I("id"), t.I("user_id")
	if s.a.DB.Int("SELECT COUNT(*) FROM sentences WHERE talk_id=?", id) == 0 {
		return s.remove(t)
	}
	n, err := s.a.DB.Changed("UPDATE talks SET state='closed',card='waiting',ended_ms=(SELECT MAX(until_ms) FROM sentences WHERE talk_id=?1) WHERE id=?1 AND state<>'closed'", id)
	if err == nil && n > 0 {
		if t, err = s.a.DB.One("SELECT * FROM talks WHERE id=?", id); err == nil && t != nil && !t.B("own_title") {
			err = s.retitle(id)
		}
		s.changed(uid, id, "state")
	}
	return err
}

// retitle names a conversation after its first telling sentence.
func (s *service) retitle(id int64) error {
	rs, err := s.a.DB.All("SELECT text FROM sentences WHERE talk_id=? AND kind='said' ORDER BY said_ms,id LIMIT 12", id)
	if err != nil {
		return err
	}
	title := "Conversation"
	for i, r := range rs {
		if t := r.S("text"); i == 0 || len(strings.Fields(t)) >= 5 {
			title = platform.Trunc(60, strings.TrimRight(t, ".!?… "))
			if len(strings.Fields(t)) >= 5 {
				break
			}
		}
	}
	_, err = s.a.DB.Run("UPDATE talks SET title=? WHERE id=?", title, id)
	return err
}

// endSilent closes conversations in which nobody has spoken for a while.
func (s *service) endSilent(now time.Time) {
	rs, err := s.a.DB.All("SELECT t.*,COALESCE(p.silence,5) AS silence FROM talks t LEFT JOIN prefs p ON p.workspace_id=t.workspace_id AND p.user_id=t.user_id WHERE t.state<>'closed'")
	if err != nil {
		slog.Error("silent conversations", "err", err)
	}
	for _, t := range rs {
		quiet := t.S("state") == "live" && t.I("seen_ms") < now.Add(-time.Duration(t.I("silence"))*time.Minute).UnixMilli()
		if quiet || t.S("state") == "paused" && t.I("paused_ms") < now.Add(-pauseLimit).UnixMilli() {
			if err := s.end(t); err != nil {
				slog.Error("end conversation", "err", err)
			}
		}
	}
}

// drop removes sentences with everything that came from them: search entries, tasks, memories,
// waiting messages and kept sound. where is written in code and may use s for the sentence.
func (s *service) drop(t Row, where string, args ...any) (int, error) {
	id := t.I("id")
	rs, err := s.a.DB.All("SELECT s.id,s.said_ms,s.until_ms FROM sentences s WHERE s.talk_id=? AND ("+where+")", append([]any{id}, args...)...)
	if err != nil {
		return 0, err
	}
	tx, err := s.a.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	files, ids := []string{}, []int64{}
	told := map[int64]gone{} // connected apps that know one of these sentences
	for _, r := range rs {
		sid := r.I("id")
		ids = append(ids, sid)
		lq, err := tx.Query("SELECT DISTINCT link_id,event IN('sentence','transcript'),COALESCE(finding_id,0) FROM deliveries WHERE talk_id=?1 AND status IN('sent','sending') AND (sentence_id=?2 OR event='transcript' OR finding_id IN(SELECT id FROM findings WHERE sentence_id=?2))", id, sid)
		if err != nil {
			return 0, err
		}
		for lq.Next() {
			var l, whole, item int64
			if err := lq.Scan(&l, &whole, &item); err != nil {
				_ = lq.Close()
				return 0, err
			}
			g := told[l]
			if whole > 0 && !slices.Contains(g.sentences, sid) {
				g.sentences = append(g.sentences, sid)
			}
			if item > 0 {
				g.items = append(g.items, item)
			}
			told[l] = g
		}
		_ = lq.Close()
		fq, err := tx.Query("SELECT file FROM sounds WHERE talk_id=? AND said_ms<=? AND until_ms>=?", id, r.I("until_ms"), r.I("said_ms"))
		if err != nil {
			return 0, err
		}
		for fq.Next() {
			var f string
			if err := fq.Scan(&f); err == nil {
				files = append(files, f)
			}
		}
		_ = fq.Close()
		for _, q := range []string{"DELETE FROM found WHERE rowid IN(SELECT id*2+1 FROM findings WHERE sentence_id=?1)", "DELETE FROM found WHERE rowid=?1*2", "DELETE FROM sentences WHERE id=?1"} {
			if _, err := tx.Exec(q, sid); err != nil {
				return 0, err
			}
		}
	}
	for _, f := range files {
		if _, err := tx.Exec("DELETE FROM sounds WHERE file=?", f); err != nil {
			return 0, err
		}
	}
	for l, g := range told {
		if err := forgetNote(tx, l, id, g); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.wipe.Store(true)
	s.erase(files)
	if x, _ := s.a.DB.One("SELECT * FROM talks WHERE id=?", id); x != nil && x.S("state") == "closed" && !x.B("own_title") && len(ids) > 0 {
		if err := s.retitle(id); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// forget removes the last five minutes of a running conversation, and whatever is still being recognised.
func (s *service) forget(t Row) (int, error) {
	if t.S("state") == "closed" || t.S("source") == "upload" {
		return 0, platform.UserError("Only a running conversation has last minutes. Remove single sentences or the whole conversation instead.")
	}
	now := time.Now()
	cut := now.Add(-forgetSpan).UnixMilli()
	if _, err := s.a.DB.Run("UPDATE talks SET forgot_ms=? WHERE id=?", now.UnixMilli(), t.I("id")); err != nil {
		return 0, err
	}
	n, err := s.drop(t, "s.until_ms>=?", cut)
	if err != nil {
		return 0, err
	}
	fs, err := s.a.DB.All("SELECT file FROM sounds WHERE talk_id=? AND until_ms>=?", t.I("id"), cut)
	if err != nil {
		return 0, err
	}
	if _, err := s.a.DB.Run("DELETE FROM sounds WHERE talk_id=? AND until_ms>=?", t.I("id"), cut); err != nil {
		return 0, err
	}
	for _, f := range fs {
		s.erase([]string{f.S("file")})
	}
	s.changed(t.I("user_id"), t.I("id"), "forgot")
	return n, nil
}

// remove deletes a conversation completely.
func (s *service) remove(t Row) error {
	id, uid := t.I("id"), t.I("user_id")
	fs, err := s.a.DB.All("SELECT file FROM sounds WHERE talk_id=?", id)
	if err != nil {
		return err
	}
	ls, err := s.a.DB.All("SELECT DISTINCT link_id FROM deliveries WHERE talk_id=? AND status IN('sent','sending')", id)
	if err != nil {
		return err
	}
	tx, err := s.a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{"DELETE FROM found WHERE rowid IN(SELECT id*2 FROM sentences WHERE talk_id=?1 UNION ALL SELECT id*2+1 FROM findings WHERE talk_id=?1)", "DELETE FROM talks WHERE id=?1", "DELETE FROM notifications WHERE href='/app/talks/'||?1"} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	for _, l := range ls {
		if err := forgetNote(tx, l.I("link_id"), id, gone{}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.wipe.Store(true)
	files := []string{}
	for _, f := range fs {
		files = append(files, f.S("file"))
	}
	s.erase(files)
	s.changed(uid, id, "removed")
	return nil
}

// erase deletes sound files. The names were made by this program.
func (s *service) erase(files []string) {
	for _, f := range files {
		if err := os.Remove(filepath.Join(s.dir, filepath.Base(f))); err != nil && !os.IsNotExist(err) {
			slog.Error("sound file could not be deleted", "err", err)
		}
	}
}
