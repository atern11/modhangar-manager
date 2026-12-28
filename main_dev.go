//go:build !windows

package main

// A small server to try the window in a browser, with the real engine behind. It is not part of the Windows program.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
)

type devHost struct {
	mu     sync.Mutex
	events []map[string]any
	pick   string
	urls   []string
}

func (d *devHost) Emit(n string, v any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, map[string]any{"name": n, "data": v})
}
func (d *devHost) OpenURL(u string)      { d.urls = append(d.urls, u); fmt.Println("URL", u) }
func (d *devHost) OpenPath(string) error { return nil }
func (d *devHost) PickFiles(string) ([]string, error) {
	return strings.Split(os.Getenv("PICK_FILE"), ";"), nil
}
func (d *devHost) PickFolder(_, s string) (string, error) { return s, nil }
func (d *devHost) RestartAsAdmin() error                  { return nil }
func (d *devHost) Links(on bool) error                    { fmt.Println("LINKS", on); return nil }
func (d *devHost) AtLogin(on bool) error                  { fmt.Println("LOGIN", on); return nil }
func (d *devHost) Muted() bool                            { return os.Getenv("MUTED") != "" }
func (d *devHost) NoticeSettings() error                  { fmt.Println("NOTICE SETTINGS"); return nil }
func (d *devHost) Show()                                  {}
func (d *devHost) Notify(title, text string) error {
	fmt.Println("NOTICE", title, "|", text)
	return nil
}
func (d *devHost) Start(exe, args, dir string) error {
	fmt.Println("START", exe, args, dir)
	return nil
}

func (d *devHost) Reopen(exe string) error { fmt.Println("REOPEN", exe); return nil }

func main() {
	h := &devHost{}
	app := NewApp(h, os.Getenv("MODHANGAR_MANAGER_DATA"))
	http.Handle("/", http.FileServer(http.Dir("frontend")))
	http.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		json.NewEncoder(w).Encode(h.events)
		h.events = nil
	})
	http.HandleFunc("/call/", func(w http.ResponseWriter, r *http.Request) {
		m := reflect.ValueOf(app).MethodByName(r.URL.Path[len("/call/"):])
		var raw []json.RawMessage
		json.NewDecoder(r.Body).Decode(&raw)
		if !m.IsValid() || len(raw) != m.Type().NumIn() {
			http.Error(w, "no such method", 404)
			return
		}
		var in []reflect.Value
		for i, b := range raw {
			v := reflect.New(m.Type().In(i))
			if err := json.Unmarshal(b, v.Interface()); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			in = append(in, v.Elem())
		}
		res := map[string]any{}
		for _, o := range m.Call(in) {
			if o.Type().Implements(reflect.TypeOf((*error)(nil)).Elem()) {
				if !o.IsNil() {
					res["error"] = o.Interface().(error).Error()
				}
			} else {
				res["value"] = o.Interface()
			}
		}
		json.NewEncoder(w).Encode(res)
	})
	fmt.Println("listening")
	fmt.Println(http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"), nil))
}
