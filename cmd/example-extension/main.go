// Command example-extension receives the tasks that a person keeps and writes them to a text file.
// It shows everything an extension has to do: check the signature, refuse old and repeated messages,
// and delete what the person deletes.
//
//	WEBHOOK_SECRET=whsec_… go run ./cmd/example-extension -addr 127.0.0.1:9000 -file tasks.md
package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type message struct {
	ID           int64
	Event        string
	Conversation struct{ ID int64 }
	Task         struct {
		ID        int64
		Text, Due string
	}
	Forget struct {
		Conversation int64
		All          bool
		Items        []int64
	}
}

// valid checks the Standard Webhooks signature in constant time.
func valid(secret string, h http.Header, body []byte, now time.Time) error {
	ts, err := strconv.ParseInt(h.Get("Webhook-Timestamp"), 10, 64)
	if err != nil || now.Sub(time.Unix(ts, 0)).Abs() > 5*time.Minute {
		return errors.New("too old")
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	if err != nil {
		return errors.New("the secret is not valid")
	}
	m := hmac.New(sha256.New, key)
	fmt.Fprintf(m, "%s.%d.%s", h.Get("Webhook-Id"), ts, body)
	for _, s := range strings.Fields(h.Get("Webhook-Signature")) {
		if got, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(s, "v1,")); err == nil && hmac.Equal(got, m.Sum(nil)) {
			return nil
		}
	}
	return errors.New("wrong signature")
}

type list struct {
	mu   sync.Mutex
	file string
	seen map[string]time.Time
}

// change rewrites the file. Each line ends with the numbers of its conversation and task.
func (l *list) change(fn func([]string) []string) error {
	b, err := os.ReadFile(l.file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	lines := []string{}
	for _, x := range strings.Split(string(b), "\n") {
		if x != "" {
			lines = append(lines, x)
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(l.file), ".tasks-*")
	if err != nil {
		return err
	}
	_, err = tmp.WriteString(strings.Join(append(fn(lines), ""), "\n"))
	if err = errors.Join(err, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), l.file)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

func (l *list) take(m message) error {
	mark := func(talk, task int64) string { return fmt.Sprintf("<!-- %d/%d -->", talk, task) }
	switch m.Event {
	case "task":
		text := strings.NewReplacer("\n", " ", "<!--", "", "-->", "").Replace(m.Task.Text)
		if m.Task.Due != "" {
			text += " (" + m.Task.Due + ")"
		}
		return l.change(func(ls []string) []string {
			id := mark(m.Conversation.ID, m.Task.ID)
			ls = slices.DeleteFunc(ls, func(x string) bool { return strings.HasSuffix(x, id) })
			return append(ls, "- [ ] "+text+" "+id)
		})
	case "forget":
		return l.change(func(ls []string) []string {
			return slices.DeleteFunc(ls, func(x string) bool {
				if m.Forget.All {
					return strings.Contains(x, fmt.Sprintf("<!-- %d/", m.Forget.Conversation))
				}
				return slices.ContainsFunc(m.Forget.Items, func(n int64) bool { return strings.HasSuffix(x, mark(m.Forget.Conversation, n)) })
			})
		})
	}
	return nil
}

func (l *list) serve(secret string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		if err := valid(secret, r.Header, body, time.Now()); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		var m message
		if json.Unmarshal(body, &m) != nil {
			http.Error(w, "not JSON", http.StatusBadRequest)
			return
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		id := r.Header.Get("Webhook-Id")
		for k, t := range l.seen {
			if time.Since(t) > 24*time.Hour {
				delete(l.seen, k)
			}
		}
		if _, again := l.seen[id]; !again {
			if err := l.take(m); err != nil {
				log.Print(err)
				http.Error(w, "could not write", http.StatusInternalServerError) // the server tries again
				return
			}
			l.seen[id] = time.Now()
			log.Printf("received %s", m.Event)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func main() {
	addr := flag.String("addr", "127.0.0.1:9000", "address to listen on")
	file := flag.String("file", "tasks.md", "text file for the tasks")
	flag.Parse()
	secret := os.Getenv("WEBHOOK_SECRET")
	if secret == "" {
		log.Fatal("set WEBHOOK_SECRET to the signing secret of the connection")
	}
	l := &list{file: *file, seen: map[string]time.Time{}}
	srv := &http.Server{Addr: *addr, Handler: l.serve(secret), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second}
	log.Printf("listening on http://%s and writing to %s", *addr, *file)
	log.Fatal(srv.ListenAndServe())
}
