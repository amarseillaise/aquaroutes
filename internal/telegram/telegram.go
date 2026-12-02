// Package telegram is a thin Telegram adapter over the core: messages → core calls and back (SPEC.md, section 6).
package telegram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"aquaroutes/internal/core"
	"aquaroutes/internal/store"
)

// Core is what the adapter needs from the core.
type Core interface {
	Create(ctx context.Context, owner string, pdf []byte) (core.View, error)
	Answer(ctx context.Context, jobID int64, seq int, a core.Answer) (core.View, error)
	Pending(ctx context.Context, owner string) (*core.View, error)
}

// API lists the Bot API methods the adapter uses (*bot.Bot).
type API interface {
	SendMessage(ctx context.Context, params *bot.SendMessageParams) (*models.Message, error)
	SendDocument(ctx context.Context, params *bot.SendDocumentParams) (*models.Message, error)
	GetFile(ctx context.Context, params *bot.GetFileParams) (*models.File, error)
	FileDownloadLink(f *models.File) string
	AnswerCallbackQuery(ctx context.Context, params *bot.AnswerCallbackQueryParams) (bool, error)
}

const (
	maxFile    = 20 << 20 // the Bot API does not give bots files larger than 20 MB
	maxMessage = 4096
	skipPrefix = "skip:"
)

// msk is the driver's time. A fixed offset: the image has no time zone database.
var msk = time.FixedZone("MSK", 3*60*60)

const help = "Пришлите PDF «Накладной на перевозку» из 1С — построю маршрут, порядок погрузки и ссылки на Яндекс.Карты.\n\n" +
	"Если координаты какой-то точки неизвестны, спрошу: ответьте координатами в виде 55.123456, 37.123456 или нажмите «Пропустить»."

type Adapter struct {
	core    Core
	api     API
	allowed map[int64]bool
	http    *http.Client
}

func New(c Core, allowed []int64) *Adapter {
	a := &Adapter{core: c, allowed: map[int64]bool{}, http: &http.Client{Timeout: time.Minute}}
	for _, id := range allowed {
		a.allowed[id] = true
	}
	return a
}

// Bind attaches the Bot API: the bot is created with a.Handle, so they are linked afterwards.
func (a *Adapter) Bind(api API) { a.api = api }

func owner(chatID int64) string { return "tg:" + strconv.FormatInt(chatID, 10) }

// Handle handles updates (bot.WithDefaultHandler).
func (a *Adapter) Handle(ctx context.Context, _ *bot.Bot, u *models.Update) {
	switch {
	case u.CallbackQuery != nil:
		a.callback(ctx, u.CallbackQuery)
	case u.Message != nil:
		a.message(ctx, u.Message)
	}
}

func (a *Adapter) message(ctx context.Context, m *models.Message) {
	chat := m.Chat.ID
	if m.From == nil || !a.allowed[m.From.ID] {
		a.send(ctx, chat, "Нет доступа.", nil)
		return
	}
	if d := m.Document; d != nil {
		if d.MimeType != "application/pdf" && !strings.HasSuffix(strings.ToLower(d.FileName), ".pdf") {
			a.send(ctx, chat, "Нужен PDF накладной.", nil)
			return
		}
		if d.FileSize > maxFile {
			a.send(ctx, chat, "Файл больше 20 МБ — Telegram не даёт боту его скачать.", nil)
			return
		}
		data, err := a.download(ctx, d.FileID)
		if err != nil {
			slog.Error("скачивание PDF", "err", err)
			a.send(ctx, chat, "Не получилось скачать файл из Telegram, пришлите ещё раз.", nil)
			return
		}
		v, err := a.core.Create(ctx, owner(chat), data)
		a.reply(ctx, chat, v, err)
		return
	}
	text := strings.TrimSpace(m.Text)
	if text == "" || text == "/start" || text == "/help" {
		a.send(ctx, chat, help, nil)
		return
	}
	p, err := a.core.Pending(ctx, owner(chat))
	if err != nil {
		a.reply(ctx, chat, core.View{}, err)
		return
	}
	if p == nil {
		a.send(ctx, chat, "Сейчас вопросов нет. Пришлите PDF накладной.", nil)
		return
	}
	if p.Question == nil { // all-maps gave no search link, so the job failed
		a.reply(ctx, chat, *p, nil)
		return
	}
	ans, err := core.ParseAnswer(text)
	if err != nil {
		a.reply(ctx, chat, *p, err)
		return
	}
	v, err := a.core.Answer(ctx, p.Question.JobID, p.Question.Seq, ans)
	a.reply(ctx, chat, v, err)
}

func (a *Adapter) callback(ctx context.Context, q *models.CallbackQuery) {
	a.api.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: q.ID})
	chat := q.From.ID
	if m := q.Message.Message; m != nil {
		chat = m.Chat.ID
	}
	if !a.allowed[q.From.ID] {
		a.send(ctx, chat, "Нет доступа.", nil)
		return
	}
	job, seq, ok := parseSkip(q.Data)
	if !ok {
		return
	}
	v, err := a.core.Answer(ctx, job, seq, core.Answer{Skip: true})
	a.reply(ctx, chat, v, err)
}

func skipData(job int64, seq int) string { return fmt.Sprintf("%s%d:%d", skipPrefix, job, seq) }

func parseSkip(data string) (int64, int, bool) {
	rest, ok := strings.CutPrefix(data, skipPrefix)
	if !ok {
		return 0, 0, false
	}
	j, s, ok := strings.Cut(rest, ":")
	if !ok {
		return 0, 0, false
	}
	job, err1 := strconv.ParseInt(j, 10, 64)
	seq, err2 := strconv.Atoi(s)
	return job, seq, err1 == nil && err2 == nil
}

func (a *Adapter) download(ctx context.Context, fileID string) ([]byte, error) {
	f, err := a.api.GetFile(ctx, &bot.GetFileParams{FileID: fileID})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.api.FileDownloadLink(f), nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxFile+1))
}

// Notify receives core notifications about job status changes (core.Service.Subscribe).
func (a *Adapter) Notify(v core.View) {
	id, ok := strings.CutPrefix(v.Owner, "tg:")
	if !ok {
		return
	}
	chat, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return
	}
	a.reply(context.Background(), chat, v, nil)
}

// reply shows the job state; err is a rejected answer (InputError) or a failure.
func (a *Adapter) reply(ctx context.Context, chat int64, v core.View, err error) {
	var ie *core.InputError
	switch {
	case errors.As(err, &ie):
		a.send(ctx, chat, ie.Msg, nil)
		if v.Question != nil {
			a.question(ctx, chat, v.Question)
		}
		return
	case err != nil:
		slog.Error("ядро", "chat", chat, "err", err)
		a.send(ctx, chat, "Внутренняя ошибка: "+err.Error(), nil)
		return
	}
	switch v.Status {
	case store.Failed:
		a.send(ctx, chat, "Не получилось. "+v.Error, nil)
	case store.NeedsInput:
		a.question(ctx, chat, v.Question)
	case store.Running:
		a.send(ctx, chat, "Все точки определены. Строю маршрут — это до 2–3 минут.", nil)
	case store.Done:
		a.done(ctx, chat, v)
	}
}

func (a *Adapter) question(ctx context.Context, chat int64, q *core.Question) {
	var b strings.Builder
	fmt.Fprintf(&b, "Нужны координаты точки (%d из %d):\n%s\n%s\n", q.Index, q.Total, q.Recipient, q.Address)
	if q.Phone != "" {
		fmt.Fprintf(&b, "Телефон: %s\n", q.Phone)
	}
	if q.Comment != "" {
		fmt.Fprintf(&b, "Комментарий: %s\n", q.Comment)
	}
	fmt.Fprintf(&b, "\n%s\n\nПришлите координаты в виде 55.123456, 37.123456 или нажмите «Пропустить».", q.Reason)
	kb := &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{
		{{Text: "Найти на Яндекс.Картах", URL: q.SearchURL}},
		{{Text: "Пропустить", CallbackData: skipData(q.JobID, q.Seq)}},
	}}
	a.send(ctx, chat, b.String(), kb)
}

func (a *Adapter) done(ctx context.Context, chat int64, v core.View) {
	if !v.CachedAt.IsZero() {
		a.send(ctx, chat, "Эта накладная уже считалась "+v.CachedAt.In(msk).Format("02.01 15:04")+" — отдаю готовый результат.", nil)
	}
	o := v.Output
	if _, err := a.api.SendDocument(ctx, &bot.SendDocumentParams{ChatID: chat, Caption: o.Summary,
		Document: &models.InputFileUpload{Filename: o.FileName, Data: bytes.NewReader(o.PDF)}}); err != nil {
		slog.Error("отправка PDF", "chat", chat, "err", err)
	}
	a.send(ctx, chat, o.Loading, nil)
	a.send(ctx, chat, o.Links, nil)
}

func (a *Adapter) send(ctx context.Context, chat int64, text string, kb models.ReplyMarkup) {
	off := true
	parts := split(text, maxMessage)
	for i, part := range parts {
		p := &bot.SendMessageParams{ChatID: chat, Text: part, LinkPreviewOptions: &models.LinkPreviewOptions{IsDisabled: &off}}
		if i == len(parts)-1 && kb != nil {
			p.ReplyMarkup = kb
		}
		if _, err := a.api.SendMessage(ctx, p); err != nil {
			slog.Error("отправка сообщения", "chat", chat, "err", err)
			return
		}
	}
}

// split cuts text at line boundaries into parts of at most limit characters.
func split(text string, limit int) []string {
	var parts []string
	var cur []rune
	for _, line := range strings.SplitAfter(text, "\n") {
		r := []rune(line)
		for len(r) > limit { // a line longer than the limit is cut as is
			if len(cur) > 0 {
				parts, cur = append(parts, string(cur)), nil
			}
			parts, r = append(parts, string(r[:limit])), r[limit:]
		}
		if len(cur)+len(r) > limit {
			parts, cur = append(parts, string(cur)), nil
		}
		cur = append(cur, r...)
	}
	if len(cur) > 0 || len(parts) == 0 {
		parts = append(parts, string(cur))
	}
	for i := range parts {
		parts[i] = strings.TrimRight(parts[i], "\n")
	}
	return parts
}
