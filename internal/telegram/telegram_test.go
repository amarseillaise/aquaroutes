package telegram

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"aquaroutes/internal/core"
	"aquaroutes/internal/store"
)

type sent struct {
	chat     any
	text     string
	kb       models.ReplyMarkup
	file     string
	fileData string
}

type fakeAPI struct {
	out      []sent
	fileURL  string
	answered []string
}

func (f *fakeAPI) SendMessage(_ context.Context, p *bot.SendMessageParams) (*models.Message, error) {
	f.out = append(f.out, sent{chat: p.ChatID, text: p.Text, kb: p.ReplyMarkup})
	return &models.Message{}, nil
}

func (f *fakeAPI) SendDocument(_ context.Context, p *bot.SendDocumentParams) (*models.Message, error) {
	u := p.Document.(*models.InputFileUpload)
	b, _ := io.ReadAll(u.Data)
	f.out = append(f.out, sent{chat: p.ChatID, text: p.Caption, file: u.Filename, fileData: string(b)})
	return &models.Message{}, nil
}

func (f *fakeAPI) GetFile(_ context.Context, p *bot.GetFileParams) (*models.File, error) {
	return &models.File{FileID: p.FileID, FilePath: "documents/file.pdf"}, nil
}

func (f *fakeAPI) FileDownloadLink(*models.File) string { return f.fileURL }

func (f *fakeAPI) AnswerCallbackQuery(_ context.Context, p *bot.AnswerCallbackQueryParams) (bool, error) {
	f.answered = append(f.answered, p.CallbackQueryID)
	return true, nil
}

type fakeCore struct {
	created []string // owner|PDF data
	answers []string
	pending *core.View
	view    core.View
	err     error
}

func (c *fakeCore) Create(_ context.Context, owner string, pdf []byte) (core.View, error) {
	c.created = append(c.created, owner+"|"+string(pdf))
	return c.view, c.err
}

func (c *fakeCore) Answer(_ context.Context, job int64, seq int, a core.Answer) (core.View, error) {
	if a.Skip {
		c.answers = append(c.answers, "skip")
	} else {
		c.answers = append(c.answers, a.Point.String())
	}
	return c.view, c.err
}

func (c *fakeCore) Pending(context.Context, string) (*core.View, error) { return c.pending, nil }

func setup(t *testing.T, c *fakeCore) (*Adapter, *fakeAPI) {
	t.Helper()
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("%PDF-test")) }))
	t.Cleanup(files.Close)
	api := &fakeAPI{fileURL: files.URL}
	a := New(c, []int64{42})
	a.Bind(api)
	return a, api
}

func msg(from int64, text string, doc *models.Document) *models.Update {
	return &models.Update{Message: &models.Message{From: &models.User{ID: from}, Chat: models.Chat{ID: from}, Text: text, Document: doc}}
}

var question = &core.Question{JobID: 7, Seq: 2, Recipient: "Газпромнефть-центр=999", Address: "Трасса М-11",
	Phone: "8-900", Reason: "Нет в базе.", SearchURL: "https://yandex.ru/maps/?text=x"}

func TestAccess(t *testing.T) {
	c := &fakeCore{}
	a, api := setup(t, c)
	a.Handle(context.Background(), nil, msg(13, "/start", nil))
	if len(api.out) != 1 || api.out[0].text != "Нет доступа." {
		t.Fatalf("%+v", api.out)
	}
}

func TestPDFToQuestion(t *testing.T) {
	c := &fakeCore{view: core.View{JobID: 7, Status: store.NeedsInput, Question: question}}
	a, api := setup(t, c)
	a.Handle(context.Background(), nil, msg(42, "", &models.Document{FileID: "f", FileName: "Накладная.PDF", FileSize: 100}))
	if len(c.created) != 1 || c.created[0] != "tg:42|%PDF-test" {
		t.Fatalf("создано %v", c.created)
	}
	if len(api.out) != 1 || api.out[0].text != "Укажите координаты точки:\n\nГазпромнефть-центр=999\nТрасса М-11\nТелефон: 8-900\n\nПришлите координаты в виде 55.123456, 37.123456 или нажмите «Пропустить», тогда точка будет исключена из маршрута." {
		t.Fatalf("вопрос %+v", api.out)
	}
	kb := api.out[0].kb.(*models.InlineKeyboardMarkup)
	if kb.InlineKeyboard[0][0].URL != question.SearchURL || kb.InlineKeyboard[1][0].CallbackData != "skip:7:2" {
		t.Fatalf("кнопки %+v", kb)
	}
}

func TestNotPDF(t *testing.T) {
	c := &fakeCore{}
	a, api := setup(t, c)
	a.Handle(context.Background(), nil, msg(42, "", &models.Document{FileID: "f", FileName: "x.xlsx", MimeType: "application/vnd.ms-excel"}))
	a.Handle(context.Background(), nil, msg(42, "", &models.Document{FileID: "f", FileName: "x.pdf", FileSize: 21 << 20}))
	if len(c.created) != 0 || len(api.out) != 2 || api.out[0].text != "Нужен PDF накладной." || !strings.Contains(api.out[1].text, "20 МБ") {
		t.Fatalf("%+v", api.out)
	}
}

func TestAnswers(t *testing.T) {
	ctx := context.Background()
	c := &fakeCore{pending: &core.View{JobID: 7, Status: store.NeedsInput, Question: question}, view: core.View{JobID: 7, Status: store.Running}}
	a, api := setup(t, c)

	a.Handle(ctx, nil, msg(42, "Трасса М-11, 75 км", nil)) // an address instead of coordinates
	if len(c.answers) != 0 || !strings.HasPrefix(api.out[0].text, "нужны координаты в виде") || !strings.Contains(api.out[1].text, "Укажите координаты точки") {
		t.Fatalf("адрес принят или вопрос не повторён: %v %+v", c.answers, api.out)
	}

	api.out = nil
	a.Handle(ctx, nil, msg(42, "56.2037, 36.8238", nil))
	if len(c.answers) != 1 || c.answers[0] != "56.203700, 36.823800" || api.out[0].text != "Все точки определены. Строю маршрут — это до 2–3 минут." {
		t.Fatalf("%v %+v", c.answers, api.out)
	}

	a.Handle(ctx, nil, &models.Update{CallbackQuery: &models.CallbackQuery{ID: "cb", From: models.User{ID: 42}, Data: "skip:7:2"}})
	if len(c.answers) != 2 || c.answers[1] != "skip" || len(api.answered) != 1 {
		t.Fatalf("пропуск кнопкой: %v %v", c.answers, api.answered)
	}

	api.out = nil
	c.view, c.err = core.View{}, &core.InputError{Msg: "Точка в 6400 км от депо — дальше 1000 км. Проверьте координаты."}
	a.Handle(ctx, nil, msg(42, "43.1, 131.9", nil))
	if api.out[0].text != c.err.Error() {
		t.Fatalf("%+v", api.out)
	}

	c.pending = nil
	api.out = nil
	a.Handle(ctx, nil, msg(42, "55.1, 37.1", nil))
	if api.out[0].text != "Сейчас вопросов нет. Пришлите PDF накладной." {
		t.Fatalf("%+v", api.out)
	}
}

func TestDoneAndNotify(t *testing.T) {
	c := &fakeCore{}
	a, api := setup(t, c)
	v := core.View{JobID: 7, Owner: "tg:42", Status: store.Done, CachedAt: time.Date(2026, 12, 1, 11, 5, 0, 0, time.UTC),
		Output: &core.Output{Summary: "Накладная № 1: 9 точек", FileName: "Маршрут 04.11.2026.pdf", PDF: []byte("%PDF"), Loading: "Погрузка", Links: "Ссылки"}}
	a.Notify(v)
	if len(api.out) != 4 {
		t.Fatalf("%+v", api.out)
	}
	if api.out[0].text != "Эта накладная уже считалась 01.12 14:05 — отдаю готовый результат." || api.out[0].chat != int64(42) {
		t.Errorf("кэш: %+v", api.out[0])
	}
	if api.out[1].file != "Маршрут 04.11.2026.pdf" || api.out[1].fileData != "%PDF" || api.out[1].text != "Накладная № 1: 9 точек" {
		t.Errorf("PDF: %+v", api.out[1])
	}
	if api.out[2].text != "Погрузка" || api.out[3].text != "Ссылки" {
		t.Errorf("тексты: %+v", api.out[2:])
	}
	api.out = nil
	a.Notify(core.View{Owner: "web:1", Status: store.Failed})
	if len(api.out) != 0 {
		t.Error("чужой владелец")
	}
}

func TestSplit(t *testing.T) {
	text := strings.Repeat("строка\n", 1000) // 7000 characters
	parts := split(text, maxMessage)
	if len(parts) != 2 || strings.Join(parts, "\n") != strings.TrimRight(text, "\n") {
		t.Fatalf("частей %d", len(parts))
	}
	for _, p := range parts {
		if n := len([]rune(p)); n > maxMessage {
			t.Errorf("часть %d символов", n)
		}
	}
	if got := split(strings.Repeat("я", 5000), maxMessage); len(got) != 2 || len([]rune(got[0])) != maxMessage {
		t.Errorf("длинная строка: %d", len(got))
	}
	if got := split("коротко", maxMessage); len(got) != 1 || got[0] != "коротко" {
		t.Errorf("%q", got)
	}
}
