package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValid(t *testing.T) {
	h := http.Header{}
	h.Set("Webhook-Id", "msg_p5jXN8AQM9LWM0D4loKWxJek")
	h.Set("Webhook-Timestamp", "1614265330")
	h.Set("Webhook-Signature", "v1,AAAA v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=")
	secret, body, at := "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw", []byte(`{"test": 2432232314}`), time.Unix(1614265330, 0)
	if err := valid(secret, h, body, at); err != nil {
		t.Error(err)
	}
	if valid(secret, h, append(body, ' '), at) == nil || valid(secret, h, body, at.Add(6*time.Minute)) == nil || valid("whsec_AAAA", h, body, at) == nil {
		t.Error("a wrong message was accepted")
	}
}

func TestList(t *testing.T) {
	l := &list{file: filepath.Join(t.TempDir(), "tasks.md"), seen: map[string]time.Time{}}
	add := func(talk, id int64, text string) {
		m := message{Event: "task"}
		m.Conversation.ID, m.Task.ID, m.Task.Text = talk, id, text
		if err := l.take(m); err != nil {
			t.Fatal(err)
		}
	}
	add(1, 7, "Buy\npaper")
	add(1, 8, "Call Jan")
	add(2, 9, "Water the plants")
	add(1, 7, "Buy more paper")
	m := message{Event: "forget"}
	m.Forget.Conversation, m.Forget.Items = 1, []int64{8}
	if err := l.take(m); err != nil {
		t.Fatal(err)
	}
	m.Forget.Conversation, m.Forget.All = 2, true
	if err := l.take(m); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(l.file); strings.TrimSpace(string(b)) != "- [ ] Buy more paper <!-- 1/7 -->" {
		t.Errorf("%s", b)
	}
	w := httptest.NewRecorder()
	l.serve("whsec_AAAA")(w, httptest.NewRequest("POST", "/", strings.NewReader("{}")))
	if w.Code != 401 {
		t.Error(w.Code)
	}
}
