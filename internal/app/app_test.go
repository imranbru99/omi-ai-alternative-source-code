package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/imranbru99/omi-ai-alternative-source-code/internal/platform"
	"github.com/imranbru99/omi-ai-alternative-source-code/web"
)

func TestSplit(t *testing.T) {
	for in, want := range map[string][]string{
		"Hello. How are you?":                      {"Hello.", "How are you?"},
		"Ask Dr. Lee at 10.30 today. Then call me": {"Ask Dr. Lee at 10.30 today.", "Then call me"},
		"He said “stop.” Then he left.":            {"He said “stop.”", "Then he left."},
		"これはペンです。いいですか？":                           {"これはペンです。", "いいですか？"},
		"No end":  {"No end"},
		"  ":      nil,
		"Wait… I": {"Wait…", "I"},
	} {
		if got := split(in); !slices.Equal(got, want) {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestParse(t *testing.T) {
	people, items, long := parse("[00:10] Nora: Good morning. All here?\n[00:20] Jan van Dam: Yes.\nAnd one more line\n00:01:05 Nora: Bye.")
	if !slices.Equal(people, []string{"Nora", "Jan van Dam"}) || len(items) != 5 || long < 55*time.Second {
		t.Fatal(people, items, long)
	}
	if items[2].speaker != 2 || items[2].from != 10_000 || items[3].speaker != 2 || items[4].from != 55_000 {
		t.Error(items)
	}
	people, items, _ = parse("We met today.\nNote: buy paper\nIt was short.\nSee https://example.com now")
	if len(people) != 0 || items[1].text != "Note: buy paper" {
		t.Error("a note is not a speaker:", people, items)
	}
}

func TestTaskIn(t *testing.T) {
	for in, want := range map[string]string{
		"I'll send the offer by Friday.":                      "Send the offer by Friday (Nora)",
		"Okay, so I need to call the printer.":                "Call the printer (Nora)",
		"Can you please book the room?":                       "Book the room",
		"Ruth, can you ask the office for the key?":           "Ask the office for the key (Ruth)",
		"Let’s test the light on Tuesday, okay":               "Test the light on Tuesday",
		"Please send photos as well.":                         "Send photos",
		"Don't forget to water the plants!":                   "Water the plants",
		"I will never do that":                                "",
		"I'll do that.":                                       "",
		"I think we should be fine.":                          "",
		"Will you?":                                           "",
		"Do I need to come again?":                            "",
		"Please write down my password hunter2 for the door.": "",
		"She will send it.":                                   "",
	} {
		if got := taskIn(line{1, "Nora", in}); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestMemoryIn(t *testing.T) {
	for in, want := range map[string]string{
		"My daughter is allergic to nuts.": "Ruth: My daughter is allergic to nuts",
		"I prefer mornings.":               "Ruth: I prefer mornings",
		"Is your birthday is in May?":      "",
		"The weather is nice.":             "",
		"My card number is 4111 1111 1111": "",
	} {
		if got := memoryIn(line{1, "Ruth", in}); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestDue(t *testing.T) {
	day := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC) // a Friday
	for in, want := range map[string]string{"by Monday": "2026-12-28", "tomorrow": "2026-12-26", "today": "2026-12-25", "on Friday": "2027-01-01", "next Saturday": "2027-01-02", "soon": ""} {
		if got := due(in, day); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// sine makes speech-like sound: loud parts with breaks between them.
func sine(rate int, parts ...int) []byte {
	var b []byte
	for i, ms := range parts {
		for n := range rate * ms / 1000 {
			v := 0.0
			if i%2 == 0 {
				v = 9000 * math.Sin(float64(n)*2*math.Pi*220/float64(rate))
			}
			b = binary.LittleEndian.AppendUint16(b, uint16(int16(v)))
		}
	}
	return b
}

func TestWAV(t *testing.T) {
	k := clip{sine(16000, 500), 16000, 1}
	got, err := readWAV(k.wav())
	if err != nil || got.rate != 16000 || got.ch != 1 || got.ms() != 500 || !bytes.Equal(got.pcm, k.pcm) {
		t.Fatal(err, got.rate, got.ms())
	}
	b := k.wav()
	for name, change := range map[string]func([]byte) []byte{
		"short": func(b []byte) []byte { return b[:20] }, "no data": func(b []byte) []byte { return b[:36] },
		"8 bit": func(b []byte) []byte { b[34] = 8; return b }, "three channels": func(b []byte) []byte { b[22] = 3; return b },
		"slow": func(b []byte) []byte { b[24], b[25] = 1, 0; return b }, "length": func(b []byte) []byte { b[16], b[17], b[18], b[19] = 255, 255, 255, 255; return b },
	} {
		if _, err := readWAV(change(bytes.Clone(b))); err == nil {
			t.Error(name, "was accepted")
		}
	}
	b[40], b[41], b[42], b[43] = 255, 255, 255, 255 // a stream without a known length
	if got, err := readWAV(b); err != nil || got.ms() != 500 {
		t.Error(err)
	}
}

func FuzzWAV(f *testing.F) {
	f.Add(clip{sine(8000, 50), 8000, 1}.wav())
	f.Fuzz(func(t *testing.T, b []byte) {
		if k, err := readWAV(b); err == nil && k.ms() < 0 {
			t.Fatal("negative length")
		}
	})
}

func TestCutter(t *testing.T) {
	pcm := sine(16000, 2500, 700, 2500, 5000, 20000)
	k := cutter{rate: 16000, ch: 1}
	total, louds := int64(0), 0
	out := func(c clip, from int64, loud bool) error {
		if from != total || c.ms() > 15_030 {
			t.Error("piece at", from, "with", c.ms(), "expected", total)
		}
		total += c.ms()
		if loud {
			louds++
		}
		return nil
	}
	for i := 0; i < len(pcm); i += 777 {
		if err := k.feed(pcm[i:min(len(pcm), i+777)], out); err != nil {
			t.Fatal(err)
		}
	}
	_ = k.flush(out)
	if d := int64(30_700) - total; d < 0 || d > 60 || louds < 4 || louds > 5 {
		t.Error("lost", d, "ms,", louds, "pieces with speech")
	}
}

func TestCorrect(t *testing.T) {
	list := []Row{{"heard": "lynn quist", "correct": "Lindqvist"}, {"heard": "ann", "correct": "Anne"}, {"heard": "a.b", "correct": "$1"}}
	if got := correct("Lynn Quist met Ann ann Hannah and a.b, axb.", list); got != "Lindqvist met Anne Anne Hannah and $1, axb." {
		t.Error(got)
	}
}

func TestSignature(t *testing.T) {
	// the example of the Standard Webhooks specification
	got := sign("whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw", "msg_p5jXN8AQM9LWM0D4loKWxJek", "1614265330", []byte(`{"test": 2432232314}`))
	if got != "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=" {
		t.Error(got)
	}
}

func TestAsk(t *testing.T) {
	if got := ask(`lift "key OR (x`); got != `"lift" "key" "OR" "(x"*` {
		t.Error(got)
	}
	if ask(` " `) != "" {
		t.Error("only quotes")
	}
	if got := string(mark("<b>\x01key\x02")); got != "&lt;b&gt;<mark>key</mark>" {
		t.Error(got)
	}
}

func fresh(t *testing.T) (*service, int64, int64) {
	t.Helper()
	a, err := platform.New(platform.Config{DataDir: t.TempDir(), Secret: "test"}, Brand, web.FS)
	if err != nil {
		t.Fatal(err)
	}
	bg, stop := context.WithCancel(context.Background())
	t.Cleanup(func() { stop(); _ = a.DB.Close() })
	if err := Setup(bg, a); err != nil {
		t.Fatal(err)
	}
	uid, err := a.CreateUser("Nora", "nora@example.test", "long-password-1", "user")
	if err != nil {
		t.Fatal(err)
	}
	ws, err := a.CreateWorkspace("Test", uid)
	if err != nil {
		t.Fatal(err)
	}
	s := newService(bg, a)
	return s, ws, uid
}

func TestSilenceEnds(t *testing.T) {
	s, ws, uid := fresh(t)
	id, err := s.start(ws, uid, Row{"source": "typed"}, []string{"Nora"})
	if err != nil {
		t.Fatal(err)
	}
	now := nowMS()
	if _, err := s.add(Row{"id": id, "workspace_id": ws, "user_id": uid}, []said{{way: "typed", text: "I need to buy paper.", from: now, to: now}}); err != nil {
		t.Fatal(err)
	}
	empty, err := s.start(ws, uid, Row{"source": "typed"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	state := func(id int64) string {
		r, _ := s.a.DB.One("SELECT state FROM talks WHERE id=?", id)
		return r.S("state")
	}
	s.endSilent(time.Now().Add(4 * time.Minute))
	if state(id) != "live" {
		t.Error("ended too early")
	}
	s.endSilent(time.Now().Add(6 * time.Minute))
	if state(id) != "closed" || state(empty) != "" {
		t.Error("the silent one should be closed and the empty one gone:", state(id), state(empty))
	}
	if _, err := s.start(ws, uid, Row{"source": "microphone"}, nil); err == nil {
		t.Error("recording started without telling anyone")
	}
}

func TestExpiry(t *testing.T) {
	s, ws, uid := fresh(t)
	id, err := s.start(ws, uid, Row{"source": "typed", "keep_days": int64(90)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := s.a.DB.One("SELECT * FROM talks WHERE id=?", id)
	if r.I("keep_days") != 30 {
		t.Error("the limit of the workspace was ignored")
	}
	if err := s.keep(r, clip{sine(16000, 300), 16000, 1}, nowMS()); err != nil {
		t.Fatal(err)
	}
	f, _ := s.a.DB.One("SELECT * FROM sounds WHERE talk_id=?", id)
	if b, err := s.play(f); err != nil || !strings.HasPrefix(b, "RIFF") {
		t.Fatal(err)
	}
	s.expire(time.Now().AddDate(0, 0, 29))
	if s.a.DB.Int("SELECT COUNT(*) FROM sounds") != 1 {
		t.Error("deleted too early")
	}
	s.expire(time.Now().AddDate(0, 0, 31))
	if _, err := s.play(f); s.a.DB.Int("SELECT COUNT(*) FROM sounds") != 0 || err == nil {
		t.Error("old sound is still there")
	}
}

func TestLeavers(t *testing.T) {
	s, ws, uid := fresh(t)
	if _, err := s.paste(ws, uid, "", "Nora: I will call you tomorrow.", "pasted", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.a.DB.Run("DELETE FROM members WHERE user_id=?", uid); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.sweep(now)
	s.sweep(now.AddDate(0, 0, 29))
	if s.a.DB.Int("SELECT COUNT(*) FROM talks") != 1 {
		t.Error("deleted before the 30 days")
	}
	s.sweep(now.AddDate(0, 0, 31))
	if s.a.DB.Int("SELECT COUNT(*) FROM talks")+s.a.DB.Int("SELECT COUNT(*) FROM found") != 0 {
		t.Error("the conversations of somebody who left are still there")
	}
}
