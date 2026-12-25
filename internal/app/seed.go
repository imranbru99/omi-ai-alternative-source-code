package app

import (
	"context"
	"time"

	"github.com/imranbru99/omi-ai-alternative-source-code/internal/platform"
)

func (s *service) starter(ws, owner int64) error {
	put := func(table string, r Row) error {
		r["workspace_id"], r["created_by"], r["created_at"] = ws, owner, platform.Now()
		_, err := s.a.DB.Insert(table, r)
		return err
	}
	for _, r := range []Row{
		{"name": "Short and friendly", "language": "en", "text": "Before we start: I would like to record this conversation, so that I can listen instead of writing. The sound is turned into text and only I can read it. Is that all right for everyone? Tell me at any time if I should pause or delete something."},
		{"name": "Formal", "language": "en", "text": "This conversation will be recorded and turned into a written transcript. Its purpose is to note decisions and tasks. Please say now if you do not agree. You may ask for a pause or for deletion at any time."},
	} {
		if err := put("announcements", r); err != nil {
			return err
		}
	}
	return nil
}

const studioTalk = `[00:00] Olivia: Before we start, I am recording this so that I can listen. Is that all right?
[00:06] Tomas: Yes, fine with me.
[00:08] Ruth: Fine, thank you for asking.
[00:12] Olivia: Good. The exhibition opens on the ninth and the north wall is still empty.
[00:19] Tomas: The printer has the large panels ready. The small labels are missing because two texts are not final.
[00:28] Ruth: I'll send the last two label texts to Tomas tomorrow.
[00:33] Tomas: Then I need to call the printer on Monday so that the labels arrive before the panels go up.
[00:41] Olivia: How long does hanging the panels take?
[00:44] Tomas: One day with two people. The north wall needs the lift, and the lift is only free on Wednesday.
[00:53] Olivia: Then we hang the panels on Wednesday. Ruth, can you ask the building office for the lift key?
[01:01] Ruth: Yes. They prefer an email, they never pick up the phone.
[01:06] Ruth: By the way, my daughter is allergic to nuts, so please no nut cake at the opening.
[01:12] Olivia: Good that you say it. I'll tell the caterer today.
[01:17] Tomas: One more thing. The light on the north wall was too warm last time and the panels looked yellow.
[01:25] Olivia: We should test the light with one panel before we hang all of them.
[01:31] Ruth: Let's do the light test on Tuesday afternoon.
[01:35] Olivia: Perfect. Thank you both, I stop the recording now.`

const doctorTalk = `[00:00] Olivia: Thanks for calling back so quickly.
[00:03] Dr. Lindqvist: Of course. The results are fine, so you can stop the tablets.
[00:10] Olivia: Great. Do I need to come in again?
[00:13] Dr. Lindqvist: Only once. Please book a short check with the front desk next Thursday.
[00:20] Olivia: I will do that. My mornings are easier than afternoons.
[00:25] Dr. Lindqvist: Then ask for a time before ten. The practice is quiet at that hour.`

const roofTalk = `[00:00] Olivia: You looked at the roof. What did you find?
[00:04] Speaker 2: Two tiles are broken behind the chimney and the gutter on the garden side is loose.
[00:12] Olivia: Is it urgent?
[00:14] Speaker 2: The tiles are. The next heavy rain goes straight into the attic.
[00:20] Speaker 2: I'll send you an offer for the tiles and the gutter by Friday.
[00:26] Olivia: Please send photos as well. I need to forward the photos to the insurance.
[00:33] Speaker 2: No problem. I work for the insurance twice a year, they want one photo from far away and one from close.`

// Seed adds sample records for the demo.
func Seed(a *platform.App, ws, owner int64) error {
	s := newService(context.Background(), a)
	if err := s.starter(ws, owner); err != nil {
		return err
	}
	now := platform.Now()
	shared := func(table string, r Row) error {
		r["workspace_id"], r["created_by"], r["created_at"] = ws, owner, now
		_, err := a.DB.Insert(table, r)
		return err
	}
	for _, r := range []Row{{"heard": "Lynn Quist", "correct": "Lindqvist"}, {"heard": "a for said", "correct": "Aforesaid"}} {
		if err := shared("spellings", r); err != nil {
			return err
		}
	}
	for _, r := range []Row{
		{"name": "Task list", "about": "Adds the tasks you keep to a text file on the office server", "maker": "Our own server", "address": "https://tasks.example.com/aforesaid", "tasks": 1, "status": "active"},
		{"name": "Weekly digest", "about": "Collects titles and summaries and sends one email on Friday", "maker": "Example Digest Ltd", "address": "https://digest.example.com/hook", "summary": 1, "status": "active"},
		{"name": "Live captions", "about": "Shows every sentence on the large screen in the meeting room", "maker": "Our own server", "address": "https://screen.example.com/captions", "sentences": 1, "suggest": 1, "status": "active"},
	} {
		if err := shared("catalogue", r); err != nil {
			return err
		}
	}
	links := map[string]int64{}
	for _, l := range []Row{{"name": "Task list", "address": "https://tasks.example.com/aforesaid", "wants": "tasks"}, {"name": "Weekly digest", "address": "https://digest.example.com/hook", "wants": "summary", "active": 0}} {
		l["workspace_id"], l["user_id"], l["secret"], l["created_at"] = ws, owner, a.Seal(newSecret()), now-9*86400
		id, err := a.DB.Insert("links", l)
		if err != nil {
			return err
		}
		links[l.S("name")] = id
	}
	talk := func(uid int64, title, text, source string, ago int64, agreed bool) (int64, error) {
		id, err := s.paste(ws, uid, title, text, source, agreed)
		if err != nil {
			return 0, err
		}
		if _, err := a.DB.Run("UPDATE talks SET started_ms=started_ms-?1*1000,ended_ms=ended_ms-?1*1000,seen_ms=seen_ms-?1*1000,created_at=created_at-?1 WHERE id=?2", ago, id); err != nil {
			return 0, err
		}
		if _, err := a.DB.Run("UPDATE sentences SET said_ms=said_ms-?1*1000,until_ms=until_ms-?1*1000 WHERE talk_id=?2", ago, id); err != nil {
			return 0, err
		}
		t, err := a.DB.One("UPDATE talks SET card='working' WHERE id=? RETURNING *", id)
		if err != nil {
			return 0, err
		}
		return id, s.card(context.Background(), t)
	}
	if _, err := talk(owner, "Call with the practice", doctorTalk, "pasted", 6*86400+7000, true); err != nil {
		return err
	}
	if _, err := talk(owner, "Roof inspection", roofTalk, "pasted", 2*86400+3000, false); err != nil {
		return err
	}
	fs, err := a.DB.All("SELECT * FROM findings WHERE user_id=? AND kind IN('task','memory')", owner)
	if err != nil {
		return err
	}
	finished := false
	for _, f := range fs {
		if err := s.decide(f, "keep", "", f.S("due")); err != nil {
			return err
		}
		if f.S("kind") == "task" && !finished {
			finished, f["status"] = true, "kept"
			if err := s.decide(f, "done", "", ""); err != nil {
				return err
			}
		}
	}
	main, err := talk(owner, "Opening of the exhibition", studioTalk, "pasted", 1500, true)
	if err != nil {
		return err
	}
	if _, err := a.DB.Run("UPDATE talks SET source='microphone',told_at=?,announcement=(SELECT text FROM announcements WHERE workspace_id=? ORDER BY id LIMIT 1) WHERE id=?", now-1500, ws, main); err != nil {
		return err
	}
	fs, err = a.DB.All("SELECT * FROM findings WHERE talk_id=? AND kind='task' ORDER BY id LIMIT 2", main)
	if err != nil {
		return err
	}
	for _, f := range fs {
		if err := s.decide(f, "keep", "", f.S("due")); err != nil {
			return err
		}
	}
	// the log of the demo shows finished deliveries, nothing was really sent
	if _, err := a.DB.Run("UPDATE deliveries SET status='sent',tries=1,code=200,done_at=created_at+1 WHERE link_id=?", links["Task list"]); err != nil {
		return err
	}
	if _, err := a.DB.Insert("deliveries", Row{"link_id": links["Task list"], "event": "test", "status": "failed", "tries": 1, "code": 503, "note": "Answered with status 503.", "created_at": now, "done_at": now}); err != nil {
		return err
	}
	if _, err := a.DB.Insert("devices", Row{"workspace_id": ws, "user_id": owner, "name": "Pocket recorder (simulator)", "hash": platform.Hash(platform.Token(24)), "prefix": "dk_demo00", "last_seen": now - 7000, "created_at": now - 8*86400}); err != nil {
		return err
	}
	// colleagues have conversations of their own, which the owner cannot see
	for _, p := range [][2]string{{"editor", "Elena: I need to order new batteries for the microphones by Friday.\nMahin: Good. We always keep ten spare ones in the drawer."}, {"viewer", "Victor: Please send me the parking permit.\nGuard: I'll print the permit today."}} {
		u, err := a.DB.One("SELECT id FROM users WHERE email=?", p[0]+"@demo.test")
		if err != nil || u == nil {
			continue
		}
		if _, err := talk(u.I("id"), "", p[1], "pasted", 9000, false); err != nil {
			return err
		}
	}
	// a conversation that is still open
	id, err := s.start(ws, owner, Row{"source": "typed", "action": "button in the browser", "started_ms": time.Now().Add(-4 * time.Minute).UnixMilli()}, []string{"Olivia", "Jonas"})
	if err != nil {
		return err
	}
	t := Row{"id": id, "workspace_id": ws, "user_id": owner}
	for i, x := range []struct {
		who  int64
		text string
		ago  int64
	}{{2, "The new shelves arrive on Thursday between eight and twelve.", 200}, {1, "Then somebody has to be at the door.", 190}, {2, "I'll take the morning, but I need the key from you.", 178}, {1, "I'll leave the key with Mahin tomorrow.", 160}, {2, "Good. The old shelves can go to the school, they asked for them.", 31}} {
		at := nowMS() - x.ago*1000 + int64(i)
		if _, err := s.add(t, []said{{way: "typed", speaker: x.who, text: x.text, from: at, to: at}}); err != nil {
			return err
		}
	}
	_, err = a.DB.Run("INSERT INTO prefs(workspace_id,user_id,silence) VALUES(?,?,30)", ws, owner)
	return err
}
