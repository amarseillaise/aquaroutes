package telegram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"aquaroutes/internal/core"
	"aquaroutes/internal/store"
)

// With the real go-telegram/bot client and a fake Bot API server: downloading a PDF
// through getFile and sending a question, a PDF and messages.
func TestRealBotClient(t *testing.T) {
	var mu sync.Mutex
	calls := map[string][]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/file/bottok/documents/a.pdf":
			w.Write([]byte("%PDF-real"))
			return
		case strings.HasSuffix(r.URL.Path, "/getFile"):
			w.Write([]byte(`{"ok":true,"result":{"file_id":"f","file_path":"documents/a.pdf"}}`))
			return
		}
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		if err := r.ParseMultipartForm(1 << 20); err == nil {
			for k, v := range r.MultipartForm.Value {
				calls[method] = append(calls[method], k+"="+v[0])
			}
			for k, fh := range r.MultipartForm.File {
				f, _ := fh[0].Open()
				b, _ := io.ReadAll(f)
				calls[method] = append(calls[method], k+"@"+fh[0].Filename+"="+string(b))
			}
		}
		w.Write([]byte(`{"ok":true,"result":{"message_id":1,"date":0,"chat":{"id":42,"type":"private"}}}`))
	}))
	defer srv.Close()

	c := &fakeCore{view: core.View{JobID: 7, Status: store.NeedsInput, Question: question}}
	a := New(c, []int64{42})
	b, err := bot.New("tok", bot.WithServerURL(srv.URL), bot.WithSkipGetMe(), bot.WithDefaultHandler(a.Handle))
	if err != nil {
		t.Fatal(err)
	}
	a.Bind(b)
	ctx := context.Background()

	a.Handle(ctx, b, msg(42, "", &models.Document{FileID: "f", FileName: "a.pdf", FileSize: 9}))
	if len(c.created) != 1 || c.created[0] != "tg:42|%PDF-real" {
		t.Fatalf("PDF не скачан через Bot API: %v", c.created)
	}
	mu.Lock()
	q := strings.Join(calls["sendMessage"], "\n")
	mu.Unlock()
	if !strings.Contains(q, "Нужны координаты точки (1 из 2)") || !strings.Contains(q, `"callback_data":"skip:7:2"`) {
		t.Fatalf("вопрос:\n%s", q)
	}

	a.Notify(core.View{Owner: "tg:42", Status: store.Done, Output: &core.Output{Summary: "итог", FileName: "Маршрут 04.11.2026.pdf",
		PDF: []byte("%PDF-out"), Loading: "Погрузка", Links: "Ссылки"}})
	mu.Lock()
	defer mu.Unlock()
	doc := strings.Join(calls["sendDocument"], "\n")
	if !strings.Contains(doc, "document@Маршрут 04.11.2026.pdf=%PDF-out") || !strings.Contains(doc, "caption=итог") {
		t.Fatalf("sendDocument:\n%s", doc)
	}
	var texts []string
	for _, kv := range calls["sendMessage"] {
		if v, ok := strings.CutPrefix(kv, "text="); ok {
			texts = append(texts, v)
		}
	}
	if len(texts) != 3 || texts[1] != "Погрузка" || texts[2] != "Ссылки" {
		t.Fatalf("сообщения %q", texts)
	}
	var preview struct {
		IsDisabled bool `json:"is_disabled"`
	}
	for _, kv := range calls["sendMessage"] {
		if v, ok := strings.CutPrefix(kv, "link_preview_options="); ok {
			json.Unmarshal([]byte(v), &preview)
		}
	}
	if !preview.IsDisabled {
		t.Error("превью ссылок не отключено")
	}
}
