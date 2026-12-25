package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/imranbru99/omi-ai-alternative-source-code/internal/agent"
	"github.com/imranbru99/omi-ai-alternative-source-code/internal/platform"
)

type (
	// Row is a database record.
	Row = platform.Row
	ctx = platform.Ctx
)

// Everything in these tables belongs to one person in one workspace. Every query names both.
// Ids are never used twice, because devices and connected apps remember them.
const schema = `
CREATE TABLE IF NOT EXISTS talks(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, title TEXT NOT NULL DEFAULT '', own_title INTEGER NOT NULL DEFAULT 0, source TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'live', card TEXT NOT NULL DEFAULT '', engine TEXT NOT NULL DEFAULT '', note TEXT NOT NULL DEFAULT '', action TEXT NOT NULL DEFAULT '', device_id INTEGER NOT NULL DEFAULT 0, announcement TEXT NOT NULL DEFAULT '', told_at INTEGER NOT NULL DEFAULT 0, agreed_at INTEGER NOT NULL DEFAULT 0, keep_days INTEGER NOT NULL DEFAULT 0, audio_ms INTEGER NOT NULL DEFAULT 0, started_ms INTEGER NOT NULL, seen_ms INTEGER NOT NULL, paused_ms INTEGER NOT NULL DEFAULT 0, forgot_ms INTEGER NOT NULL DEFAULT 0, ended_ms INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_talks ON talks(user_id,workspace_id,id);
CREATE INDEX IF NOT EXISTS ix_talks_state ON talks(state);
CREATE TABLE IF NOT EXISTS speakers(talk_id INTEGER NOT NULL REFERENCES talks(id) ON DELETE CASCADE, label INTEGER NOT NULL, name TEXT NOT NULL DEFAULT '', PRIMARY KEY(talk_id,label));
CREATE TABLE IF NOT EXISTS sentences(id INTEGER PRIMARY KEY AUTOINCREMENT, talk_id INTEGER NOT NULL REFERENCES talks(id) ON DELETE CASCADE, kind TEXT NOT NULL DEFAULT 'said', way TEXT NOT NULL, speaker INTEGER NOT NULL DEFAULT 1, text TEXT NOT NULL, said_ms INTEGER NOT NULL, until_ms INTEGER NOT NULL, edited INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_sentences ON sentences(talk_id,id);
CREATE TABLE IF NOT EXISTS findings(id INTEGER PRIMARY KEY AUTOINCREMENT, talk_id INTEGER NOT NULL REFERENCES talks(id) ON DELETE CASCADE, sentence_id INTEGER NOT NULL REFERENCES sentences(id) ON DELETE CASCADE, workspace_id INTEGER NOT NULL, user_id INTEGER NOT NULL, kind TEXT NOT NULL, text TEXT NOT NULL, due TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'offered', origin TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, decided_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_findings ON findings(user_id,workspace_id,kind,status);
CREATE INDEX IF NOT EXISTS ix_findings_talk ON findings(talk_id);
CREATE INDEX IF NOT EXISTS ix_findings_sentence ON findings(sentence_id);
CREATE TABLE IF NOT EXISTS sounds(id INTEGER PRIMARY KEY AUTOINCREMENT, talk_id INTEGER NOT NULL REFERENCES talks(id) ON DELETE CASCADE, file TEXT NOT NULL, ms INTEGER NOT NULL, size INTEGER NOT NULL, said_ms INTEGER NOT NULL, until_ms INTEGER NOT NULL, created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_sounds ON sounds(talk_id);
CREATE TABLE IF NOT EXISTS pieces(talk_id INTEGER NOT NULL REFERENCES talks(id) ON DELETE CASCADE, n INTEGER NOT NULL, PRIMARY KEY(talk_id,n));
CREATE TABLE IF NOT EXISTS devices(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, prefix TEXT NOT NULL, last_seen INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS links(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL, address TEXT NOT NULL, wants TEXT NOT NULL, secret TEXT NOT NULL, only_agreed INTEGER NOT NULL DEFAULT 1, active INTEGER NOT NULL DEFAULT 1, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_links ON links(user_id,workspace_id);
CREATE TABLE IF NOT EXISTS deliveries(id INTEGER PRIMARY KEY AUTOINCREMENT, link_id INTEGER NOT NULL REFERENCES links(id) ON DELETE CASCADE, event TEXT NOT NULL, talk_id INTEGER REFERENCES talks(id) ON DELETE CASCADE, sentence_id INTEGER REFERENCES sentences(id) ON DELETE CASCADE, finding_id INTEGER REFERENCES findings(id) ON DELETE CASCADE, info TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'waiting', tries INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL DEFAULT 0, code INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, done_at INTEGER NOT NULL DEFAULT 0);
CREATE UNIQUE INDEX IF NOT EXISTS ux_deliveries ON deliveries(link_id,event,COALESCE(talk_id,0),COALESCE(sentence_id,0),COALESCE(finding_id,0)) WHERE event NOT IN('test','forget');
CREATE INDEX IF NOT EXISTS ix_deliveries_due ON deliveries(status,next_at);
CREATE INDEX IF NOT EXISTS ix_deliveries_talk ON deliveries(talk_id);
CREATE INDEX IF NOT EXISTS ix_deliveries_sentence ON deliveries(sentence_id);
CREATE INDEX IF NOT EXISTS ix_deliveries_finding ON deliveries(finding_id);
CREATE TABLE IF NOT EXISTS prefs(workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, silence INTEGER NOT NULL DEFAULT 5, sound_days INTEGER NOT NULL DEFAULT 0, text_days INTEGER NOT NULL DEFAULT 0, use_model INTEGER NOT NULL DEFAULT 1, PRIMARY KEY(workspace_id,user_id));
CREATE TABLE IF NOT EXISTS house(workspace_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE, address TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '', token TEXT NOT NULL DEFAULT '', language TEXT NOT NULL DEFAULT '', sound_days INTEGER NOT NULL DEFAULT 30);
CREATE TABLE IF NOT EXISTS gone(workspace_id INTEGER NOT NULL, user_id INTEGER NOT NULL, since INTEGER NOT NULL, PRIMARY KEY(workspace_id,user_id));
CREATE VIRTUAL TABLE IF NOT EXISTS found USING fts5(text, tokenize='unicode61 remove_diacritics 2');
INSERT INTO found(found,rank) VALUES('secure-delete',1);
`

type service struct {
	a    *platform.App
	bg   context.Context
	dir  string // kept sound
	env  Row    // speech service of the whole installation
	wipe atomic.Bool
	busy sync.Map      // connected apps that are being served
	ear  chan struct{} // at most this many speech requests at a time
}

func newService(bg context.Context, a *platform.App) *service {
	s := &service{a: a, bg: bg, dir: filepath.Join(a.Cfg.DataDir, "sound"), ear: make(chan struct{}, 8)}
	s.env = Row{"address": os.Getenv("SPEECH_BASE_URL"), "model": os.Getenv("SPEECH_MODEL"), "key": os.Getenv("SPEECH_API_KEY"), "language": os.Getenv("SPEECH_LANGUAGE")}
	return s
}

// Setup registers modules, pages and background work.
func Setup(bg context.Context, a *platform.App) error {
	s := newService(bg, a)
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	for _, m := range s.modules() {
		if err := a.AddResource(m); err != nil {
			return err
		}
	}
	if _, err := a.DB.Exec(schema); err != nil {
		return err
	}
	// work that was interrupted: cards can be made again, but a message to another program may have arrived already
	if _, err := a.DB.Exec("UPDATE talks SET card='waiting' WHERE card='working'; UPDATE deliveries SET status='failed',done_at=unixepoch(),note='The server stopped while sending. It may have arrived.' WHERE status='sending'"); err != nil {
		return err
	}
	s.pages()
	s.minePages()
	s.linkPages()
	s.deviceRoutes()
	a.Dashboard = s.listen
	a.Starter = s.starter
	a.Every(bg, 5*time.Second, func(context.Context) { s.endSilent(time.Now()) })
	a.Every(bg, time.Second, func(x context.Context) { s.cards(x) })
	a.Every(bg, 500*time.Millisecond, func(context.Context) { s.deliver() })
	a.Every(bg, 20*time.Second, func(context.Context) { s.expire(time.Now()) })
	a.Every(bg, time.Hour, func(context.Context) { s.sweep(time.Now()) })
	a.Every(bg, 2*time.Second, func(context.Context) { s.scrub() })
	return nil
}

// scrub empties the write-ahead log after a deletion, so that removed text does not stay in the file.
func (s *service) scrub() {
	if !s.wipe.Load() {
		return
	}
	if r, err := s.a.DB.One("PRAGMA wal_checkpoint(TRUNCATE)"); err == nil && r.I("busy") == 0 {
		s.wipe.Store(false)
	}
}

func (s *service) modules() []*platform.Resource {
	receives := func(k, label string) platform.Field {
		return platform.Field{Name: k, Label: label, Type: "bool"}
	}
	return []*platform.Resource{
		{Key: "announcements", Title: "Announcements", Singular: "announcement", Order: "id", Desc: "What people hear or read before a recording starts. Shared with the whole workspace.", Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "language", Label: "Language code", Type: "text", Default: "en", List: true, Help: "Used to choose the voice when the text is read aloud, for example en, de or bn."},
			{Name: "text", Label: "Text", Type: "textarea", Required: true, List: true, Help: "Say who records, why, what is kept and how to object."},
		}, Show: func(c *ctx, r Row) error {
			return c.Render("announcement", Row{"Title": r.S("name"), "Rec": r, "Write": c.Can("editor")})
		}, Check: func(_ *ctx, r Row) error {
			if len([]rune(r.S("text"))) > 1000 {
				return platform.UserError("Keep the announcement under 1,000 characters.")
			}
			return nil
		}},
		{Key: "spellings", Title: "Spellings", Singular: "spelling", Order: "heard", Desc: "Names and terms that speech recognition gets wrong. They are corrected in every new recording of the workspace.", Fields: []platform.Field{
			{Name: "heard", Label: "What is recognised", Type: "text", Required: true, List: true},
			{Name: "correct", Label: "What it should be", Type: "text", Required: true, List: true},
		}},
		{Key: "catalogue", Title: "Extension catalogue", Singular: "catalogue entry", Write: "manager", Order: "name", Desc: "Programs that people in this workspace may connect to their own conversations. Each person decides for themselves, and later changes here never alter a connection that exists.", Show: s.showEntry, Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "about", Label: "What it does", Type: "text", Required: true, List: true},
			{Name: "maker", Label: "Who runs it", Type: "text", List: true},
			{Name: "address", Label: "Address", Type: "url", Required: true, Help: "Receives signed POST requests."},
			receives("sentences", "Receives every sentence while people speak"), receives("transcript", "Receives the finished transcript"), receives("summary", "Receives title and summary"), receives("tasks", "Receives tasks that were kept"), receives("memories", "Receives memories that were kept"), receives("suggest", "May suggest tasks and memories in its answer"),
			{Name: "status", Label: "Status", Type: "select", Options: []string{"active", "draft"}, Default: "active", List: true},
		}, Check: func(_ *ctx, r Row) error {
			if len(wanted(r)) == 0 {
				return platform.UserError("Choose at least one thing that the extension receives.")
			}
			return s.checkAddress(r.S("address"))
		}},
	}
}

// model returns the language model of a workspace or of the installation.
func (s *service) model(ws Row) agent.Model {
	m := agent.Model{Base: ws.S("llm_base"), Name: ws.S("llm_model"), Key: s.a.Open(ws.S("llm_key")), AllowPrivate: s.a.Cfg.AllowPrivateNet}
	if !m.Ready() {
		m.Base, m.Name, m.Key = s.a.Cfg.LLMBase, s.a.Cfg.LLMModel, s.a.Cfg.LLMKey
	}
	return m
}

func (s *service) prefs(ws, uid int64) Row {
	if r, _ := s.a.DB.One("SELECT * FROM prefs WHERE workspace_id=? AND user_id=?", ws, uid); r != nil {
		return r
	}
	return Row{"silence": int64(5), "sound_days": int64(0), "text_days": int64(0), "use_model": int64(1)}
}

func (s *service) house(ws int64) Row {
	if r, _ := s.a.DB.One("SELECT * FROM house WHERE workspace_id=?", ws); r != nil {
		return r
	}
	return Row{"sound_days": int64(30)}
}

func (s *service) zone(uid int64) *time.Location {
	u, _ := s.a.DB.One("SELECT timezone FROM users WHERE id=?", uid)
	if l, err := time.LoadLocation(u.S("timezone")); err == nil {
		return l
	}
	return time.UTC
}

func first(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return s
}

func nowMS() int64 { return time.Now().UnixMilli() }
