// Command simulator behaves like a wearable recorder, so that the device protocol can be tried without hardware.
//
//	go run ./cmd/simulator -server http://127.0.0.1:8080 -key dk_… -text examples/conversation.txt
//	go run ./cmd/simulator -server http://127.0.0.1:8080 -key dk_… -wav recording.wav
package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

type device struct {
	server, key string
	http        *http.Client
}

// refusal is an answer that is not a success.
type refusal struct {
	code int
	text string
}

func (r refusal) Error() string { return fmt.Sprintf("the server answered %d: %s", r.code, r.text) }

func (d device) send(method, path, contentType string, body io.Reader, out any) error {
	rq, err := http.NewRequest(method, strings.TrimRight(d.server, "/")+path, body)
	if err != nil {
		return err
	}
	rq.Header.Set("Authorization", "Bearer "+d.key)
	rq.Header.Set("Content-Type", contentType)
	rs, err := d.http.Do(rq)
	if err != nil {
		return err
	}
	defer rs.Body.Close()
	b, err := io.ReadAll(io.LimitReader(rs.Body, 1<<20))
	if err != nil {
		return err
	}
	if rs.StatusCode > 299 {
		var e struct{ Error string }
		_ = json.Unmarshal(b, &e)
		return refusal{rs.StatusCode, e.Error}
	}
	return json.Unmarshal(b, out)
}

func (d device) json(path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return d.send("POST", path, "application/json", bytes.NewReader(b), out)
}

func main() {
	server := flag.String("server", "http://127.0.0.1:8080", "address of the server")
	key := flag.String("key", os.Getenv("DEVICE_KEY"), "device key, or set DEVICE_KEY")
	wav := flag.String("wav", "", "16-bit WAV file that is streamed as if it were spoken now")
	text := flag.String("text", "", "text file with one “Name: sentence” per line")
	speed := flag.Float64("speed", 1, "2 sends twice as fast as real time")
	keep := flag.Bool("open", false, "leave the conversation open at the end")
	flag.Parse()
	if *key == "" || (*wav == "") == (*text == "") || *speed <= 0 {
		log.Fatal("give a -key and either -wav or -text")
	}
	log.SetFlags(0)
	d := device{*server, *key, &http.Client{Timeout: 10 * time.Minute}}
	fmt.Println("“I am going to record this conversation. Is that all right for everyone?”")
	var err error
	if *text != "" {
		err = d.speak(*text, *speed, *keep)
	} else {
		err = d.stream(*wav, *speed, *keep)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func (d device) start(people []string) (string, error) {
	var out struct{ Talk int64 }
	err := d.json("/device/v1/talks", map[string]any{"told": true, "action": "simulated button", "people": people}, &out)
	if err == nil {
		fmt.Printf("light on: recording conversation %d\n", out.Talk)
	}
	return fmt.Sprintf("/device/v1/talks/%d", out.Talk), err
}

func (d device) finish(path string, keep bool) error {
	if keep {
		return nil
	}
	var out struct{ State string }
	err := d.json(path+"/end", struct{}{}, &out)
	if err == nil {
		fmt.Println("light off: the conversation has ended")
	}
	return err
}

// stopped reports whether the person paused or ended the conversation in the browser.
func stopped(err error) bool {
	var r refusal
	return errors.As(err, &r) && r.code == http.StatusConflict
}

func (d device) speak(file string, speed float64, keep bool) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	type part struct {
		who  int
		text string
	}
	parts, people, label := []part{}, []string{}, map[string]int{}
	for sc := bufio.NewScanner(f); sc.Scan(); {
		who, said, ok := strings.Cut(sc.Text(), ": ")
		if !ok {
			who, said = "Speaker", sc.Text()
		}
		if strings.TrimSpace(said) == "" {
			continue
		}
		if label[who] == 0 {
			people = append(people, who)
			label[who] = len(people)
		}
		parts = append(parts, part{label[who], said})
	}
	path, err := d.start(people)
	if err != nil {
		return err
	}
	for i, p := range parts {
		time.Sleep(time.Duration(float64(len(p.text)) * 60 / speed * float64(time.Millisecond)))
		var out struct{ State string }
		if err := d.json(path+"/text", map[string]any{"text": p.text, "speaker": p.who, "n": i + 1}, &out); stopped(err) {
			fmt.Println("light off:", err)
			return nil
		} else if err != nil {
			return err
		}
		fmt.Printf("  %s: %s\n", people[p.who-1], p.text)
	}
	return d.finish(path, keep)
}

// samples finds format and data of a WAV file.
func samples(b []byte) (pcm []byte, rate, ch int, err error) {
	bad := errors.New("the file is not a 16-bit PCM WAV file")
	if len(b) < 44 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, 0, 0, bad
	}
	for p := 12; p+8 <= len(b); {
		n := int(binary.LittleEndian.Uint32(b[p+4:]))
		body := b[p+8:]
		switch string(b[p : p+4]) {
		case "fmt ":
			if len(body) < 16 || binary.LittleEndian.Uint16(body) != 1 || binary.LittleEndian.Uint16(body[14:]) != 16 {
				return nil, 0, 0, bad
			}
			ch, rate = int(binary.LittleEndian.Uint16(body[2:])), int(binary.LittleEndian.Uint32(body[4:]))
		case "data":
			if rate == 0 || ch == 0 {
				return nil, 0, 0, bad
			}
			return body[:min(n, len(body))], rate, ch, nil
		}
		if n < 0 || n > len(body) {
			break
		}
		p += 8 + n + n%2
	}
	return nil, 0, 0, bad
}

func (d device) stream(file string, speed float64, keep bool) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	pcm, rate, ch, err := samples(b)
	if err != nil {
		return err
	}
	path, err := d.start(nil)
	if err != nil {
		return err
	}
	second := rate * ch * 2
	for len(pcm) > 0 {
		part := pcm[:min(len(pcm), second*60)] // a new request every minute
		pcm = pcm[len(part):]
		r, w := io.Pipe()
		go func() {
			for step := second / 10; len(part) > 0; {
				n := min(step, len(part))
				if _, err := w.Write(part[:n]); err != nil {
					return
				}
				part = part[n:]
				time.Sleep(time.Duration(float64(100*time.Millisecond) / speed))
			}
			_ = w.Close()
		}()
		var out struct{ Sentences int }
		err := d.send("POST", path+"/stream", fmt.Sprintf("audio/pcm; rate=%d; channels=%d", rate, ch), r, &out)
		_ = r.Close()
		if stopped(err) {
			fmt.Println("light off:", err)
			return nil
		} else if err != nil {
			return err
		}
		fmt.Printf("  %d sentences understood\n", out.Sentences)
	}
	return d.finish(path, keep)
}
