package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/imranbru99/omi-ai-alternative-source-code/internal/agent"
	"github.com/imranbru99/omi-ai-alternative-source-code/internal/platform"
)

const (
	maxPiece  = 2 << 20 // bytes
	maxLength = 60_000  // milliseconds of one piece
	maxUpload = 5 << 20
)

var (
	errAudio   = platform.UserError("Send 16-bit PCM sound as a WAV file with one or two channels at 8,000 to 48,000 Hz.")
	errType    = platform.UserError("Use the content type audio/wav, or audio/pcm with rate and channels.")
	errPaused  = platform.UserError("This conversation is paused.")
	errEnded   = platform.UserError("This conversation has ended.")
	errNoEar   = platform.UserError("No speech service is connected, so sound cannot be turned into text here.")
	errTooLong = platform.UserError("One piece of sound may be 60 seconds long.")
)

// clip is checked PCM sound.
type clip struct {
	pcm      []byte
	rate, ch int
}

func (k clip) ms() int64 { return int64(len(k.pcm)) * 1000 / int64(k.rate*k.ch*2) }

// readWAV checks a WAV file and returns its samples.
func readWAV(b []byte) (clip, error) {
	k := clip{}
	if len(b) < 44 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return k, errAudio
	}
	for p := 12; p+8 <= len(b); {
		n := int64(binary.LittleEndian.Uint32(b[p+4:]))
		body := b[p+8:]
		switch string(b[p : p+4]) {
		case "fmt ":
			if n < 16 || len(body) < 16 {
				return k, errAudio
			}
			ch, bits, rate := binary.LittleEndian.Uint16(body[2:]), binary.LittleEndian.Uint16(body[14:]), binary.LittleEndian.Uint32(body[4:])
			if binary.LittleEndian.Uint16(body) != 1 || bits != 16 || ch < 1 || ch > 2 || rate < 8000 || rate > 48000 {
				return k, errAudio
			}
			k.rate, k.ch = int(rate), int(ch)
		case "data":
			if k.rate == 0 {
				return k, errAudio
			}
			// programs that stream do not know the length and write 0 or the maximum
			size := int64(len(body))
			if n > 0 && n < size {
				size = n
			}
			size -= size % int64(k.ch*2)
			if size == 0 {
				return k, platform.UserError("The recording is empty.")
			}
			k.pcm = body[:size]
			return k, nil
		}
		if n += n % 2; n > int64(len(body)) {
			break
		}
		p += 8 + int(n)
	}
	return k, errAudio
}

// wav puts a header in front of the samples.
func (k clip) wav() []byte {
	var h bytes.Buffer
	h.WriteString("RIFF")
	for _, v := range []any{uint32(36 + len(k.pcm)), []byte("WAVEfmt "), uint32(16), uint16(1), uint16(k.ch), uint32(k.rate), uint32(k.rate * k.ch * 2), uint16(k.ch * 2), uint16(16), []byte("data"), uint32(len(k.pcm))} {
		_ = binary.Write(&h, binary.LittleEndian, v)
	}
	return append(h.Bytes(), k.pcm...)
}

// format reads the content type of a sound upload. rate is 0 for a WAV file.
func format(contentType string) (rate, ch int, err error) {
	t, p, _ := mime.ParseMediaType(contentType)
	switch t {
	case "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave":
		return 0, 0, nil
	case "audio/pcm":
		num := func(k string, d int) int {
			if v, err := strconv.Atoi(p[k]); err == nil {
				return v
			}
			return d
		}
		if rate, ch = num("rate", 16000), num("channels", 1); rate < 8000 || rate > 48000 || ch < 1 || ch > 2 {
			return 0, 0, errAudio
		}
		return rate, ch, nil
	}
	return 0, 0, errType
}

// loudness is the root mean square of 16-bit samples.
func loudness(pcm []byte) float64 {
	n, sum := len(pcm)/2, 0.0
	if n == 0 {
		return 0
	}
	for i := 0; i < n; i++ {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[i*2:])))
		sum += v * v
	}
	return math.Sqrt(sum / float64(n))
}

const quiet = 80 // about -52 dB: below this nobody speaks near the microphone

// cutter divides a stream into pieces at short breaks, so that words stay whole.
type cutter struct {
	rate, ch  int
	buf, rest []byte
	peak      float64
	still     int   // milliseconds of quiet at the end
	done      int64 // milliseconds that were given away
}

const frameMS = 30

// feed takes sound and calls out for each piece. loud is false when nobody spoke in it.
func (k *cutter) feed(b []byte, out func(c clip, from int64, loud bool) error) error {
	k.rest = append(k.rest, b...)
	size := k.rate * k.ch * 2 * frameMS / 1000
	size -= size % (k.ch * 2)
	for len(k.rest) >= size {
		f := k.rest[:size]
		l := loudness(f)
		k.peak = max(k.peak*0.995, l)
		k.buf = append(k.buf, f...)
		k.rest = k.rest[size:]
		if l < max(quiet, k.peak*0.12) {
			k.still += frameMS
		} else {
			k.still = 0
		}
		ms := int64(len(k.buf)) * 1000 / int64(k.rate*k.ch*2)
		if ms >= 1800 && k.still >= 480 || ms >= 15000 {
			if err := k.flush(out); err != nil {
				return err
			}
		}
	}
	return nil
}

func (k *cutter) flush(out func(c clip, from int64, loud bool) error) error {
	if len(k.buf) == 0 {
		return nil
	}
	c, from, loud := clip{k.buf, k.rate, k.ch}, k.done, false
	step := max(2, k.rate*k.ch*2*frameMS/1000/2*2)
	for i := 0; i < len(k.buf) && !loud; i += step {
		loud = loudness(k.buf[i:min(len(k.buf), i+step)]) >= quiet
	}
	k.done += c.ms()
	k.buf, k.still = nil, 0
	return out(c, from, loud)
}

// ears returns the speech service of a workspace or of the installation. It is nil when there is none.
func (s *service) ears(ws int64) Row {
	if h := s.house(ws); h.S("address") != "" && h.S("model") != "" {
		return Row{"address": h.S("address"), "model": h.S("model"), "key": s.a.Open(h.S("token")), "language": h.S("language")}
	}
	if s.env.S("address") != "" && s.env.S("model") != "" {
		return s.env
	}
	return nil
}

// reason describes a failed request without addresses, keys or what the other side answered.
func reason(err error) string {
	var ue platform.UserError
	var ne net.Error
	var mf *agent.Failure
	switch {
	case errors.As(err, &mf): // these texts are written so that they are safe to show
		return strings.ToUpper(mf.Error()[:1]) + mf.Error()[1:] + "."
	case errors.As(err, &ue):
		return ue.Error()
	case strings.Contains(err.Error(), "addresses are blocked"):
		return "The address is private, and this server does not allow private addresses."
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "No answer in time."
	}
	return "The address could not be reached."
}

// hear asks the speech service for the text of a clip.
func (s *service) hear(x context.Context, ear Row, k clip, hint string) (string, error) {
	x, cancel := context.WithTimeout(x, 40*time.Second)
	defer cancel()
	select {
	case s.ear <- struct{}{}:
		defer func() { <-s.ear }()
	case <-x.Done():
		return "", x.Err()
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	_ = w.WriteField("model", ear.S("model"))
	_ = w.WriteField("response_format", "json")
	if l := ear.S("language"); l != "" {
		_ = w.WriteField("language", l)
	}
	if hint != "" {
		_ = w.WriteField("prompt", hint)
	}
	f, err := w.CreateFormFile("file", "speech.wav")
	if err == nil {
		_, err = f.Write(k.wav())
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return "", err
	}
	rq, err := http.NewRequestWithContext(x, "POST", strings.TrimRight(ear.S("address"), "/")+"/audio/transcriptions", &b)
	if err != nil {
		return "", platform.UserError("The address is not valid.")
	}
	rq.Header.Set("Content-Type", w.FormDataContentType())
	if ear.S("key") != "" {
		rq.Header.Set("Authorization", "Bearer "+ear.S("key"))
	}
	cl := agent.Client(s.a.Cfg.AllowPrivateNet, 40*time.Second)
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer cl.CloseIdleConnections()
	rs, err := cl.Do(rq)
	if err != nil {
		return "", err
	}
	defer rs.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(rs.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if rs.StatusCode != 200 {
		slog.Warn("speech service refused the request", "status", rs.StatusCode, "answer", platform.Trunc(300, string(raw))) // people see the status only
		return "", platform.UserError(fmt.Sprintf("The speech service answered with status %d.", rs.StatusCode))
	}
	var out struct{ Text *string }
	if json.Unmarshal(raw, &out) != nil || out.Text == nil {
		return "", platform.UserError("The speech service sent an answer without text.")
	}
	return platform.Trunc(8000, strings.TrimSpace(*out.Text)), nil
}

func wordy(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// correct applies the spellings of the workspace to whole words.
func correct(text string, list []Row) string {
	for _, r := range list {
		h := strings.TrimSpace(r.S("heard"))
		if h == "" {
			continue
		}
		re, err := regexp.Compile(`(?i)` + regexp.QuoteMeta(h))
		if err != nil {
			continue
		}
		var b strings.Builder
		from := 0
		for _, m := range re.FindAllStringIndex(text, -1) {
			before, _ := utf8.DecodeLastRuneInString(text[:m[0]])
			after, _ := utf8.DecodeRuneInString(text[m[1]:])
			if wordy(before) || wordy(after) {
				continue
			}
			b.WriteString(text[from:m[0]] + r.S("correct"))
			from = m[1]
		}
		text = b.String() + text[from:]
	}
	return text
}

func (s *service) spellings(ws int64) (list []Row, hint string) {
	list, _ = s.a.DB.All("SELECT heard,correct FROM spellings WHERE workspace_id=? ORDER BY LENGTH(heard) DESC LIMIT 200", ws)
	seen := map[string]bool{}
	for _, r := range list {
		if w := clean(r.S("correct"), 60); !seen[w] && len(hint) < 400 {
			seen[w] = true
			hint += w + ", "
		}
	}
	return list, strings.TrimSuffix(hint, ", ")
}

// takes reports why a conversation does not accept sound, or nil.
func takes(t Row) error {
	switch t.S("state") {
	case "live":
		return nil
	case "paused":
		return errPaused
	}
	return errEnded
}

// record turns one piece of sound into sentences. from is when it was spoken.
func (s *service) record(x context.Context, t Row, k clip, speaker, from int64, way string) ([]int64, error) {
	ms, ws, id := k.ms(), t.I("workspace_id"), t.I("id")
	if ms > maxLength {
		return nil, errTooLong
	}
	ear := s.ears(ws)
	if ear == nil {
		return nil, errNoEar
	}
	// every started minute of a conversation counts once
	was, err := s.a.DB.One("UPDATE talks SET audio_ms=audio_ms+?1,seen_ms=MAX(seen_ms,?2) WHERE id=?3 RETURNING audio_ms", ms, nowMS(), id)
	if err != nil || was == nil {
		return nil, errors.Join(err, errEnded)
	}
	minutes := func(ms int64) int64 { return (ms + 59_999) / 60_000 }
	if n := minutes(was.I("audio_ms")) - minutes(was.I("audio_ms")-ms); n > 0 {
		if err := s.a.Spend(ws, "minutes", n); err != nil {
			_, _ = s.a.DB.Run("UPDATE talks SET audio_ms=audio_ms-? WHERE id=?", ms, id)
			return nil, err
		}
	}
	list, hint := s.spellings(ws)
	text, err := s.hear(x, ear, k, hint)
	if err != nil && x.Err() == nil && !errors.Is(err, context.DeadlineExceeded) {
		time.Sleep(400 * time.Millisecond)
		text, err = s.hear(x, ear, k, hint)
	}
	var items []said
	if err != nil {
		items = []said{{kind: "gap", way: way, speaker: speaker, text: fmt.Sprintf("%d seconds could not be turned into text. %s", max(1, ms/1000), reason(err)), from: from, to: from + ms}}
	} else if items = spread(correct(text, list), way, speaker, from, from+ms); len(items) == 0 {
		return nil, nil
	}
	if t.I("keep_days") > 0 {
		if err := s.keep(t, k, from); err != nil {
			slog.Error("sound could not be kept", "err", err)
		}
	}
	return s.add(t, items)
}

// keep stores one piece of sound encrypted until its day comes.
func (s *service) keep(t Row, k clip, from int64) error {
	name := platform.Token(16)
	if err := os.WriteFile(filepath.Join(s.dir, name), []byte(s.a.Seal(string(k.wav()))), 0o600); err != nil {
		return err
	}
	now := platform.Now()
	n, err := s.a.DB.Changed("INSERT INTO sounds(talk_id,file,ms,size,said_ms,until_ms,created_at,expires_at) SELECT ?1,?2,?3,?4,?5,?6,?7,?8 WHERE EXISTS(SELECT 1 FROM talks WHERE id=?1 AND forgot_ms<?5)", t.I("id"), name, k.ms(), len(k.pcm), from, from+k.ms(), now, now+t.I("keep_days")*86400)
	if err != nil || n == 0 {
		s.erase([]string{name})
	}
	return err
}

// intake works through an uploaded recording and closes the conversation.
func (s *service) intake(t Row, k clip) {
	defer func() {
		if v := recover(); v != nil {
			slog.Error("recording", "value", v)
		}
		if err := s.end(t); err != nil {
			slog.Error("recording", "err", err)
		}
	}()
	cut, begin := cutter{rate: k.rate, ch: k.ch}, t.I("started_ms")
	one := func(c clip, from int64, loud bool) error {
		if now, err := s.a.DB.One("SELECT state FROM talks WHERE id=?", t.I("id")); err != nil || now == nil || now.S("state") == "closed" {
			return errors.Join(err, errEnded)
		}
		if !loud {
			return s.bg.Err()
		}
		_, err := s.record(s.bg, t, c, 1, begin+from, "upload")
		return err
	}
	err := cut.feed(k.pcm, one)
	if err == nil {
		cut.buf = append(cut.buf, cut.rest...)
		err = cut.flush(one)
	}
	var ue platform.UserError
	if errors.As(err, &ue) && ue != errEnded {
		_, _ = s.add(t, []said{{kind: "gap", way: "upload", text: "The rest of the recording was not turned into text. " + ue.Error(), from: begin + cut.done, to: begin + k.ms()}})
	}
}

// expire deletes sound and conversations whose time is over.
func (s *service) expire(now time.Time) {
	fs, err := s.a.DB.All("SELECT id,file FROM sounds WHERE expires_at<=?", now.Unix())
	for _, f := range fs {
		s.erase([]string{f.S("file")})
		if _, err = s.a.DB.Run("DELETE FROM sounds WHERE id=?", f.I("id")); err == nil {
			s.wipe.Store(true)
		}
	}
	if err != nil {
		slog.Error("old sound", "err", err)
	}
	rs, err := s.a.DB.All("SELECT t.* FROM talks t JOIN prefs p ON p.workspace_id=t.workspace_id AND p.user_id=t.user_id WHERE t.state='closed' AND p.text_days>0 AND t.ended_ms<?-p.text_days*86400000 LIMIT 200", now.UnixMilli())
	if err != nil {
		slog.Error("old conversations", "err", err)
	}
	for _, t := range rs {
		if err := s.remove(t); err != nil {
			slog.Error("old conversations", "err", err)
		}
	}
}

// sweep removes sound files that no conversation owns, and what people left behind 30 days after they left a workspace.
func (s *service) sweep(now time.Time) {
	fs, err := os.ReadDir(s.dir)
	if err != nil {
		slog.Error("sound folder", "err", err)
	}
	for _, f := range fs {
		if i, err := f.Info(); err == nil && now.Sub(i.ModTime()) > time.Hour && s.a.DB.Int("SELECT COUNT(*) FROM sounds WHERE file=?", f.Name()) == 0 {
			s.erase([]string{f.Name()})
		}
	}
	if _, err := s.a.DB.Exec("DELETE FROM gone WHERE EXISTS(SELECT 1 FROM members m WHERE m.workspace_id=gone.workspace_id AND m.user_id=gone.user_id)"); err != nil {
		slog.Error("people who left", "err", err)
		return
	}
	for _, table := range []string{"talks", "links", "devices"} {
		if _, err := s.a.DB.Run("INSERT OR IGNORE INTO gone(workspace_id,user_id,since) SELECT DISTINCT workspace_id,user_id,? FROM "+table+" t WHERE NOT EXISTS(SELECT 1 FROM members m WHERE m.workspace_id=t.workspace_id AND m.user_id=t.user_id)", now.Unix()); err != nil {
			slog.Error("people who left", "err", err)
		}
	}
	rs, err := s.a.DB.All("SELECT * FROM gone WHERE since<?", now.AddDate(0, 0, -30).Unix())
	if err != nil {
		slog.Error("people who left", "err", err)
	}
	for _, g := range rs {
		if err := s.removeAll(g.I("workspace_id"), g.I("user_id")); err == nil {
			_, err = s.a.DB.Run("DELETE FROM gone WHERE workspace_id=? AND user_id=?", g.I("workspace_id"), g.I("user_id"))
			if err != nil {
				slog.Error("people who left", "err", err)
			}
		}
	}
}

// removeAll deletes everything of one person in one workspace.
func (s *service) removeAll(ws, uid int64) error {
	rs, err := s.a.DB.All("SELECT * FROM talks WHERE workspace_id=? AND user_id=?", ws, uid)
	if err != nil {
		return err
	}
	for _, t := range rs {
		if err := s.remove(t); err != nil {
			return err
		}
	}
	for _, table := range []string{"links", "devices", "prefs"} {
		if _, err := s.a.DB.Run("DELETE FROM "+table+" WHERE workspace_id=? AND user_id=?", ws, uid); err != nil {
			return err
		}
	}
	return nil
}

// tone is one second of a quiet test sound.
func tone() clip {
	b := make([]byte, 0, 32000)
	for i := range 16000 {
		b = binary.LittleEndian.AppendUint16(b, uint16(int16(3000*math.Sin(float64(i)*2*math.Pi*440/16000))))
	}
	return clip{b, 16000, 1}
}
